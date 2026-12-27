---
title: Notifications
---

Dkron can send a message by Telegram, email or both each time a job finishes, whether it succeeds or fails. A job with retries notifies once, after the last attempt. A job that runs on several nodes notifies once per node.

Admins choose the types and their parameters in the **Notifications** page of the web UI. The settings are stored in the cluster, so they apply to every server without a restart. Save them, then use **Send test** to check them.

## Telegram

1. Talk to [@BotFather](https://t.me/BotFather) to create a bot, and copy its token.
2. Send a message to the bot, or add it to a group.
3. Find the chat ID in `https://api.telegram.org/bot<token>/getUpdates`. IDs of groups are negative. Public channels can use `@name`.

The message includes the last 1500 characters of the output. The servers need access to `api.telegram.org`.

## Email

Set the SMTP server and the sender. Port `465` uses TLS from the start, other ports upgrade to TLS if the server supports it.

Each email goes to the **Email recipients** of the job, or to the default recipient if the job has none.

The [`mail-*` options](/docs/basics/configuration) are used until the settings are saved for the first time. After that only `mail-payload` and `mail-subject-prefix` still apply.

## Settings of each job

The **Notifications** section of the job form changes who is notified about that job, and how:

| Setting | API field | Values |
|---|---|---|
| When to notify | `notify_on` | `failure`, `success`, `never`, or empty for every time |
| Notify with | `notify_by` | `telegram`, `email`, or empty for both |
| Telegram chats | `telegram_chat_id` | IDs or `@channel` names separated by commas, or empty for the default chat |
| Email recipients | `owner_email` | Addresses separated by commas, or empty for the default recipient |

A type is only used if an admin has enabled it in the **Notifications** page. All the jobs use the same bot, which must be in each chat. Webhooks and Cronitor, which are set in the configuration of the servers, don't follow these settings.

## Use the API

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" localhost:8080/v1/notifications -d '{
  "telegram": {"enabled": true, "bot_token": "123456:ABC-DEF", "chat_id": "-1001234"},
  "email": {"enabled": false}
}'

curl -X POST -H "Authorization: Bearer $TOKEN" localhost:8080/v1/notifications/telegram/test
```

`PUT` replaces all the settings, except that an empty `bot_token` or `password` keeps the saved one. They are never returned.

:::caution
The bot token and the mail password are stored unencrypted in the data directory of the servers. Without [authentication](/docs/usage/authentication), anyone who can reach the API can change these settings.
:::
