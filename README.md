# Intake

A small service that saves JSON sent to it, for example from an iOS Shortcut, and returns it through a read API. It is written in Go and stores everything in one SQLite file.

## Run

Create a `.env` with two different tokens (generate each with `openssl rand -hex 32`):

```sh
cp .env.example .env
```

With Docker:

```sh
docker build -t intake .
docker run -d --name intake --restart unless-stopped -p 8080:8080 \
  -e WRITE_TOKEN=... -e READ_TOKEN=... -v intake-data:/data intake
```

Or with Go:

```sh
set -a; . ./.env; set +a
go run .
```

Put it behind an HTTPS proxy before using it over the internet, because the tokens are sent with every request. Run only one instance per database file.

| Variable | Default | |
|---|---|---|
| `WRITE_TOKEN` | required | Can only save |
| `READ_TOKEN` | required | Can only read |
| `PORT` | `8080` | |
| `DB_PATH` | `data/intake.db` (`/data/intake.db` in Docker) | |

## API

Send the token as `Authorization: Bearer <token>`.

| Endpoint | Token | |
|---|---|---|
| `POST /requests` | write | Save the body, any valid JSON up to 1 MB |
| `GET /requests` | read | List, newest first |
| `GET /requests/{id}` | read | Get one |
| `/mcp` | read | MCP server, see below |
| `GET /health` | none | Check that the service and database work |

**Saving** takes two optional query parameters: `source`, a label for where the request came from, and `id`, your own unique id. The response is `201` with the `id` and `received_at`. Sending an `id` that is already saved returns `200` with the original's details and stores nothing new, so it is safe to retry.

```sh
curl -X POST "http://localhost:8080/requests?source=iphone" \
  -H "Authorization: Bearer $WRITE_TOKEN" -d '{"note": "hi"}'
```

**Listing** takes `source`, `limit` (1 to 100, default 50) and `before`. For the next page, pass the response's `next_before` as `before`. It is `null` on the last page.

```sh
curl "http://localhost:8080/requests?source=iphone&limit=20" \
  -H "Authorization: Bearer $READ_TOKEN"
```

## iOS Shortcut

Add a **Get Contents of URL** action:

- **URL:** `https://your-domain/requests?source=iphone`
- **Method:** POST
- **Headers:** `Authorization` set to `Bearer <WRITE_TOKEN>`
- **Request Body:** JSON, then add your fields

Shortcuts may not stop on an error response, so check that the result contains an `id` if you need to know it was saved. Remove the token before sharing the Shortcut.

## MCP

`/mcp` is an MCP server (streamable HTTP) with one read-only tool, `list_requests`. It takes the same `source`, `limit` and `before` as `GET /requests`, with a default limit of 20. To add it to Claude Code:

```sh
claude mcp add --transport http intake https://your-domain/mcp \
  --header "Authorization: Bearer $READ_TOKEN"
```

For clients that only take a URL, use `https://your-domain/mcp?token=<READ_TOKEN>`. Treat that whole URL as a password: anyone who has it can read every saved request, and proxies may log it. To revoke it, change `READ_TOKEN` and restart.

Clients that only support OAuth sign-in can't connect. Saved payloads reach the model as they were sent, so only give the write token to senders you trust.

## Test

```sh
go test -race ./...
```
