package sms

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	smsfeedback "github.com/dronm/smsfeedback"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dronm/notifier/internal/config"
)

type Service struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
	cfg    config.SMSConfig
}

type sendCandidate struct {
	ID            int64
	AppID         int64
	Tel           string
	Body          string
	Login         string
	Password      string
	Sign          string
	ServiceActive bool
}

type deliveryCandidate struct {
	ID            int64
	AppID         int64
	SMSID         string
	Login         string
	Password      string
	ServiceActive bool
}

func NewService(pool *pgxpool.Pool, logger *slog.Logger, cfg config.SMSConfig) *Service {
	return &Service{pool: pool, logger: logger, cfg: cfg}
}

func (s *Service) SendPending(ctx context.Context) error {
	cutoff := time.Now().Add(-s.cfg.Send.MaxAge)

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin sms send tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	rows, err := tx.Query(ctx, `
		SELECT
			m.id,
			m.app_id,
			COALESCE(m.tel, ''),
			COALESCE(m.body, ''),
			COALESCE(a.smsfeedback_params->>'login', ''),
			COALESCE(a.smsfeedback_params->>'pwd', ''),
			COALESCE(a.smsfeedback_params->>'sign', ''),
			COALESCE((a.smsfeedback_params->>'active')::boolean, FALSE) AS service_active
		FROM notifications.sms AS m
		LEFT JOIN public.apps AS a ON a.id = m.app_id
		WHERE COALESCE(m.sent, FALSE) = FALSE
			AND m.date_time >= $1
		ORDER BY m.date_time, m.id
		FOR UPDATE OF m SKIP LOCKED
		LIMIT $2
	`, cutoff, s.cfg.Send.BatchSize)
	if err != nil {
		return fmt.Errorf("select pending sms: %w", err)
	}
	defer rows.Close()

	candidates := make([]sendCandidate, 0, s.cfg.Send.BatchSize)
	for rows.Next() {
		var item sendCandidate
		if err := rows.Scan(
			&item.ID,
			&item.AppID,
			&item.Tel,
			&item.Body,
			&item.Login,
			&item.Password,
			&item.Sign,
			&item.ServiceActive,
		); err != nil {
			return fmt.Errorf("scan pending sms: %w", err)
		}
		candidates = append(candidates, item)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate pending sms: %w", err)
	}

	for _, item := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}

		if !item.ServiceActive {
			if err := s.storeSendError(ctx, tx, item.ID, "smsfeedback service is inactive for app"); err != nil {
				return err
			}
			continue
		}
		if item.Login == "" || item.Password == "" || item.Sign == "" {
			if err := s.storeSendError(ctx, tx, item.ID, "smsfeedback credentials are incomplete"); err != nil {
				return err
			}
			continue
		}
		if item.Tel == "" || item.Body == "" {
			if err := s.storeSendError(ctx, tx, item.ID, "sms message is incomplete"); err != nil {
				return err
			}
			continue
		}

		smsID, sendErr := smsfeedback.SendSMS(item.Login, item.Password, item.Tel, item.Body, item.Sign, "")
		if sendErr != nil {
			if err := s.storeSendError(ctx, tx, item.ID, sendErr.Error()); err != nil {
				return err
			}
			if s.cfg.Send.ErrorBackoff > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(s.cfg.Send.ErrorBackoff):
				}
			}
			continue
		}

		if _, err := tx.Exec(ctx, `
			UPDATE notifications.sms
			SET
				sent = TRUE,
				sent_date_time = NOW(),
				sms_id = $1,
				error_str = NULL
			WHERE id = $2
		`, smsID, item.ID); err != nil {
			return fmt.Errorf("mark sms as sent: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit sms send tx: %w", err)
	}

	return nil
}

func (s *Service) CheckDelivery(ctx context.Context) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin sms delivery tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	rows, err := tx.Query(ctx, `
		SELECT
			s.id,
			s.app_id,
			COALESCE(s.sms_id, ''),
			COALESCE(a.smsfeedback_params->>'login', ''),
			COALESCE(a.smsfeedback_params->>'pwd', ''),
			COALESCE((a.smsfeedback_params->>'active')::boolean, FALSE) AS service_active
		FROM notifications.sms AS s
		LEFT JOIN public.apps AS a ON a.id = s.app_id
		WHERE COALESCE(s.sent, FALSE) = TRUE
			AND s.delivered_date_time IS NULL
			AND COALESCE(s.sms_id, '') <> ''
		ORDER BY s.app_id, s.sent_date_time, s.id
		FOR UPDATE OF s SKIP LOCKED
		LIMIT $1
	`, s.cfg.Delivery.BatchSize)
	if err != nil {
		return fmt.Errorf("select sms for delivery check: %w", err)
	}
	defer rows.Close()

	items := make([]deliveryCandidate, 0, s.cfg.Delivery.BatchSize)
	for rows.Next() {
		var item deliveryCandidate
		if err := rows.Scan(
			&item.ID,
			&item.AppID,
			&item.SMSID,
			&item.Login,
			&item.Password,
			&item.ServiceActive,
		); err != nil {
			return fmt.Errorf("scan sms delivery check row: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate sms delivery rows: %w", err)
	}

	for _, group := range groupByApp(items) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(group) == 0 {
			continue
		}

		if !group[0].ServiceActive {
			for _, item := range group {
				if err := s.storeDeliveryError(ctx, tx, item.ID, "smsfeedback service is inactive for app"); err != nil {
					return err
				}
			}
			continue
		}
		if group[0].Login == "" || group[0].Password == "" {
			for _, item := range group {
				if err := s.storeDeliveryError(ctx, tx, item.ID, "smsfeedback delivery credentials are incomplete"); err != nil {
					return err
				}
			}
			continue
		}

		for _, chunk := range chunkDeliveryCandidates(group, s.cfg.Delivery.CheckChunkSize) {
			ids := make([]string, 0, len(chunk))
			bySMSID := make(map[string]deliveryCandidate, len(chunk))
			for _, item := range chunk {
				ids = append(ids, item.SMSID)
				bySMSID[item.SMSID] = item
			}

			result, checkErr := smsfeedback.GetDelivered(group[0].Login, group[0].Password, ids)
			if checkErr != nil {
				for _, item := range chunk {
					if err := s.storeDeliveryError(ctx, tx, item.ID, checkErr.Error()); err != nil {
						return err
					}
				}
				continue
			}

			for smsID, delivered := range result {
				item, ok := bySMSID[smsID]
				if !ok {
					continue
				}
				if _, err := tx.Exec(ctx, `
					UPDATE notifications.sms
					SET
						delivered = $1,
						delivered_date_time = NOW(),
						error_str = NULL
					WHERE id = $2
				`, delivered, item.ID); err != nil {
					return fmt.Errorf("update sms delivery status: %w", err)
				}
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit sms delivery tx: %w", err)
	}

	return nil
}

func (s *Service) storeSendError(ctx context.Context, tx pgx.Tx, id int64, errorText string) error {
	_, err := tx.Exec(ctx, `
		UPDATE notifications.sms
		SET error_str = $1
		WHERE id = $2
	`, truncateError(errorText), id)
	if err != nil {
		return fmt.Errorf("store sms send error: %w", err)
	}
	return nil
}

func (s *Service) storeDeliveryError(ctx context.Context, tx pgx.Tx, id int64, errorText string) error {
	_, err := tx.Exec(ctx, `
		UPDATE notifications.sms
		SET error_str = $1
		WHERE id = $2
	`, truncateError(errorText), id)
	if err != nil {
		return fmt.Errorf("store sms delivery error: %w", err)
	}
	return nil
}

func groupByApp(items []deliveryCandidate) [][]deliveryCandidate {
	groups := make([][]deliveryCandidate, 0)
	if len(items) == 0 {
		return groups
	}

	current := make([]deliveryCandidate, 0)
	currentAppID := items[0].AppID
	for _, item := range items {
		if item.AppID != currentAppID {
			groups = append(groups, current)
			current = make([]deliveryCandidate, 0)
			currentAppID = item.AppID
		}
		current = append(current, item)
	}
	if len(current) > 0 {
		groups = append(groups, current)
	}
	return groups
}

func chunkDeliveryCandidates(items []deliveryCandidate, size int) [][]deliveryCandidate {
	if size <= 0 {
		return [][]deliveryCandidate{items}
	}
	chunks := make([][]deliveryCandidate, 0, (len(items)+size-1)/size)
	for start := 0; start < len(items); start += size {
		end := start + size
		if end > len(items) {
			end = len(items)
		}
		chunks = append(chunks, items[start:end])
	}
	return chunks
}

func truncateError(value string) string {
	const maxLen = 4000
	if len(value) <= maxLen {
		return value
	}
	return value[:maxLen]
}
