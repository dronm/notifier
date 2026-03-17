package tm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	tmapi "github.com/dronm/tm"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dronm/notifier/internal/config"
)

type Service struct {
	pool       *pgxpool.Pool
	logger     *slog.Logger
	cfg        config.TMConfig
	httpClient *http.Client
}

type messageCandidate struct {
	ID          int64
	AppID       int64
	Method      string
	RawMessage  []byte
	Token       string
	Callback    bool
	CallbackURL string
	CallbackKey string
}

func NewService(pool *pgxpool.Pool, logger *slog.Logger, cfg config.TMConfig) *Service {
	return &Service{
		pool:   pool,
		logger: logger,
		cfg:    cfg,
		httpClient: &http.Client{
			Timeout: cfg.CallbackTimeout,
		},
	}
}

func (s *Service) SendPending(ctx context.Context) error {
	cutoff := time.Now().Add(-s.cfg.Send.MaxAge)

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin telegram send tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	rows, err := tx.Query(ctx, `
		SELECT
			m.id,
			m.app_id,
			COALESCE(NULLIF(m.message_type, ''), 'sendMessage') AS method,
			COALESCE(m.message, '{}'::jsonb)::text,
			COALESCE(a.tm_params->>'token', ''),
			COALESCE(m.callback, FALSE) AS callback,
			COALESCE(NULLIF(a.callback_url, ''), a.tm_params->>'inMessageNotificationURL', '') AS callback_url,
			COALESCE(a.callback_key, '') AS callback_key
		FROM notifications.tm_out_messages AS m
		LEFT JOIN public.apps AS a ON a.id = m.app_id
		WHERE COALESCE(m.sent, FALSE) = FALSE
			AND m.date_time >= $1
		ORDER BY m.date_time, m.id
		FOR UPDATE OF m SKIP LOCKED
		LIMIT $2
	`, cutoff, s.cfg.Send.BatchSize)
	if err != nil {
		return fmt.Errorf("select pending telegram messages: %w", err)
	}
	defer rows.Close()

	items := make([]messageCandidate, 0, s.cfg.Send.BatchSize)
	for rows.Next() {
		var item messageCandidate
		if err := rows.Scan(
			&item.ID,
			&item.AppID,
			&item.Method,
			&item.RawMessage,
			&item.Token,
			&item.Callback,
			&item.CallbackURL,
			&item.CallbackKey,
		); err != nil {
			return fmt.Errorf("scan telegram row: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate telegram rows: %w", err)
	}

	proxyConfig := s.proxyConfig()

	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}

		if item.Token == "" {
			if err := s.storeSendError(ctx, tx, item.ID, "telegram token is empty"); err != nil {
				return err
			}
			if item.Callback {
				if callbackErr := s.sendCallback(ctx, item, false, "telegram token is empty"); callbackErr != nil {
					s.logger.Warn("telegram callback failed", slog.Int64("message_id", item.ID), slog.Any("error", callbackErr))
				}
			}
			continue
		}

		params, err := normalizeMessage([]byte(item.RawMessage))
		if err != nil {
			if storeErr := s.storeSendError(ctx, tx, item.ID, err.Error()); storeErr != nil {
				return storeErr
			}
			if item.Callback {
				if callbackErr := s.sendCallback(ctx, item, false, err.Error()); callbackErr != nil {
					s.logger.Warn("telegram callback failed", slog.Int64("message_id", item.ID), slog.Any("error", callbackErr))
				}
			}
			continue
		}

		_, sendErr := tmapi.RequestJSON(item.Token, item.Method, params, proxyConfig)
		if sendErr != nil {
			if err := s.storeSendError(ctx, tx, item.ID, sendErr.Error()); err != nil {
				return err
			}
			if item.Callback {
				if callbackErr := s.sendCallback(ctx, item, false, sendErr.Error()); callbackErr != nil {
					s.logger.Warn("telegram callback failed", slog.Int64("message_id", item.ID), slog.Any("error", callbackErr))
				}
			}
			continue
		}

		if _, err := tx.Exec(ctx, `
			UPDATE notifications.tm_out_messages
			SET
				sent = TRUE,
				sent_date_time = NOW(),
				error_str = NULL
			WHERE id = $1
		`, item.ID); err != nil {
			return fmt.Errorf("mark telegram row as sent: %w", err)
		}

		if item.Callback {
			if callbackErr := s.sendCallback(ctx, item, true, ""); callbackErr != nil {
				s.logger.Warn("telegram callback failed", slog.Int64("message_id", item.ID), slog.Any("error", callbackErr))
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit telegram send tx: %w", err)
	}

	return nil
}

func (s *Service) proxyConfig() *tmapi.ProxyConfig {
	if strings.TrimSpace(s.cfg.Proxy.Address) == "" {
		return nil
	}
	return &tmapi.ProxyConfig{
		Address:  s.cfg.Proxy.Address,
		Username: s.cfg.Proxy.Username,
		Password: s.cfg.Proxy.Password,
	}
}

func normalizeMessage(raw []byte) (map[string]string, error) {
	decoded := make(map[string]any)
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("decode telegram message: %w", err)
	}

	result := make(map[string]string, len(decoded))
	for key, value := range decoded {
		switch typed := value.(type) {
		case nil:
			result[key] = ""
		case string:
			result[key] = typed
		case json.Number:
			result[key] = typed.String()
		default:
			result[key] = fmt.Sprint(typed)
		}
	}
	return result, nil
}

func (s *Service) sendCallback(ctx context.Context, item messageCandidate, success bool, errText string) error {
	callbackURL := strings.TrimSpace(item.CallbackURL)
	if callbackURL == "" {
		return nil
	}

	callbackKey := strings.TrimSpace(item.CallbackKey)
	if callbackKey == "" {
		callbackKey = s.cfg.DefaultCallbackKey
	}

	baseURL := callbackURL
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		baseURL = "http://" + baseURL
	}

	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		return fmt.Errorf("parse callback url: %w", err)
	}

	query := parsedURL.Query()
	query.Set("k", callbackKey)
	query.Set("id", fmt.Sprintf("%d", item.ID))
	query.Set("tp", "out")
	if success {
		query.Set("out_res", "1")
		query.Set("out_error", "")
	} else {
		query.Set("out_res", "0")
		query.Set("out_error", errText)
	}
	parsedURL.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return fmt.Errorf("build callback request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute callback request: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("callback returned status %d", resp.StatusCode)
	}

	return nil
}

func (s *Service) storeSendError(ctx context.Context, tx pgx.Tx, id int64, errorText string) error {
	_, err := tx.Exec(ctx, `
		UPDATE notifications.tm_out_messages
		SET error_str = $1
		WHERE id = $2
	`, truncateError(errorText), id)
	if err != nil {
		return fmt.Errorf("store telegram error: %w", err)
	}
	return nil
}

func truncateError(value string) string {
	const maxLen = 4000
	if len(value) <= maxLen {
		return value
	}
	return value[:maxLen]
}
