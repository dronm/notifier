# notifier

A small Go service that polls PostgreSQL and sends SMS and Telegram notifications.

## What it does

- Polls `notifications.sms` for unsent SMS rows and sends them with `github.com/dronm/smsfeedback`.
- Polls `notifications.sms` for sent but not yet checked rows and updates delivery status with `sms.GetDelivered()`.
- Polls `notifications.tm_out_messages` for unsent Telegram rows and sends them with `github.com/dronm/tm`.
- Optionally performs Telegram callbacks for rows where `callback = true`.
- Stops gracefully on `SIGINT` / `SIGTERM`.

## Assumptions

- `apps.smsfeedback_params` contains `login`, `pwd`, `sign`, and optional `active`.
- `apps.tm_params` contains `token`, and may contain `inMessageNotificationURL` as a backward-compatible callback URL.
- `apps.callback_url` and `apps.callback_key` are preferred for Telegram callbacks.
- `notifications.tm_out_messages.message_type` is used as Telegram method name. Empty value falls back to `sendMessage`.
- `notifications.tm_out_messages.message` is converted to `map[string]string` before calling `tm.RequestJSON()`.
- SMS rows older than `NOTIFIER_SMS_SEND_MAX_AGE` and Telegram rows older than `NOTIFIER_TM_SEND_MAX_AGE` are skipped.

## Run

```bash
go mod tidy
go run ./cmd/notifier
```

## Configuration

Copy `.env.example` to `.env` and adjust values.
