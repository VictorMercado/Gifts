# 🎁 Gifts

Shared gift lists for families and friend groups. A host creates an event and adds everyone's name; each person opens the link, taps their name, and adds gifts. There are no accounts. Lists update live for everyone through Server‑Sent Events.

## Run it

```sh
go run .                       # http://localhost:8080
go run . -addr :3000 -data /var/lib/gifts
go run . -scrape "https://…"   # debug: see what the scraper finds on a product page
go test ./...
```

Everything (templates, CSS, htmx) is embedded, so `go build` gives you one static binary. The SQLite database and uploaded photos live in `-data` (default `./data`).

## Stack

| Layer | Choice | Why |
|---|---|---|
| Server | Go stdlib `net/http` (1.22+ routing), `html/template` | No framework needed |
| Storage | SQLite via `modernc.org/sqlite` (pure Go, no cgo) | Single file, zero setup |
| Live updates | SSE at `/e/{event}/stream` | One-way server push is exactly what's needed |
| Client | [htmx](https://htmx.org) + SSE extension (vendored in `static/`) | Server-rendered HTML; you write almost no JS |
| Screenshot reading | Anthropic Go SDK, structured JSON output | Reads name/price/link from a photo of the page |
| Scraping | `golang.org/x/net/html` | JSON-LD → Shopify JSON → OpenGraph/microdata → Amazon-specific selectors |

Hand-written JavaScript is limited to three one-line inline handlers: a form reset, the Share button, and confirm dialogs. Every form also works with JavaScript disabled.

### How live updates work

Every change publishes a tiny SSE event (`people` or `gifts-{personID}`) to everyone viewing that event. Page sections listen with `hx-trigger="sse:gifts-12"` and re-fetch their own HTML fragment. When a phone wakes up and reconnects, the server sends `resync`, so it catches up on anything it missed.

### Scraper

Paste any link, even share-sheet text like "Check this out https://…", and the gift is saved right away. A background goroutine then fetches the page, fills in the name, price and photo, and pushes the update over SSE. Whatever you typed yourself is never overwritten. `↻ Price` re-checks the current price.

Some large retailers (Amazon, Etsy, Best Buy, LEGO, IKEA, REI) block automated requests. Those gifts show "That store didn't share details — tap Edit to add them." Walmart, Target, and most Shopify and JSON-LD stores work. Fetches to private or loopback addresses are refused, to prevent SSRF.

## Screenshots → gifts (Claude)

Many big stores block automated requests. To work around that, a guest can take a screenshot of the product page on their phone and tap **📸 Add from a screenshot**. Their own browser already loaded the page, so no bot check is involved. Claude reads the name, current price (it skips crossed-out prices, shipping, and "save $X") and the link from the address bar, and the product photo is cropped out of the screenshot. As with links, the gift appears right away and fills in live.

No address bar in the screenshot? Claude deduces the store from the logo, layout and labels, then runs a web search (up to 3 queries) for the product page. A link is kept only if it actually came back in the search results. If no page is found, the gift gets a Google search link for the product name plus the store. A pasted image (📋 Paste image) goes through the same import.

- The button only shows up once an API key is configured.
- Model: **Claude Opus 5.5** by default (about 1¢ per screenshot), or **Claude Haiku 5.5** (under 0.1¢). Change it in the admin portal.
- Opus requests turn on Anthropic's server-side refusal fallback, so a declined request is retried on a fallback model.
- Screenshots are sent to Anthropic to be read. The admin page says so.

## Admin portal (`/admin`)

- **First run:** the server prints a one-time setup link to its log (`/admin/setup?token=…`). Open it to set the admin password, which is stored as a PBKDF2 hash. Alternatively, set an `ADMIN_PASSWORD` environment variable and nothing is stored.
- **Anthropic API key and model:** paste the key there. It is stored in the SQLite database, and a key saved there overrides the `ANTHROPIC_API_KEY` environment variable. *Test connection* checks the key without spending tokens.
- **All events:** lists every event, with links to open each one or manage it as host. Useful when a host loses their link.

Environment variables are optional: `ADDR`, `DATA_DIR`, `ADMIN_PASSWORD`, `ANTHROPIC_API_KEY`. Without a key, everything works except screenshot reading.

## Themes

Themes are picked by today's date: the holiday first, otherwise the (northern-hemisphere) season. A host can also lock a theme for their event. To preview any theme, add `?theme=halloween` to a URL or visit `/themes`.

Holidays: New Year's, Valentine's Day, St. Patrick's Day, Easter (computed), Mother's Day, Father's Day, 4th of July, Halloween, Thanksgiving (4th Thursday), Christmas. Birthday can be picked manually. Seasons: Winter, Spring, Summer, Fall.

Each theme sets only two hues. All colors are derived from them in CSS, so every theme automatically gets light and dark palettes. The header toggle cycles Auto (follows the system) → Dark → Light and is stored in a cookie, so pages render the right mode with no flash.

## "Auth" model

- **Host**: whoever creates the event gets a host cookie and a secret host link (`/e/{id}/host?key=…`) to manage the event from other devices. Only the host can add or remove people and change settings.
- **Guests**: tapping a name sets a per-event cookie. You can only edit gifts on the list your browser picked, and you can browse everyone else's list read-only. This prevents accidents, not malice, as the brief asked.
- Event IDs are random, so lists can't be guessed.

## Event chat

Each event has a chat (`/e/{id}/chat`, linked from the event page and every profile). Members post under the name they picked; a visitor without an identity is asked to pick one first. New messages go out over the event's SSE stream (`chat`), so every open chat refreshes instantly. The newest 150 messages are shown, each up to 1000 characters. Messages keep the author's name if that member is removed, and are deleted with the event.

## Number draw

Each event has a number draw (`/e/{id}/draw`). Members tap **Enter room**. When every member is in, the room locks on its own; anyone already inside can also lock it early with whoever is present. Each participant then taps **Draw** and gets a number from 1 to N, where N is the head count at lock time. Numbers never repeat: each draw picks at random (crypto/rand) from the numbers still free, inside one transaction, and the table has a `UNIQUE(event_id, number)` backstop. Every step goes out over the SSE stream (`draw`). The host can reset at any time; participants can start a new round once every number is drawn.

## Install as an app (PWA)

The site can be installed on a phone's home screen: on iPhone, Share → Add to Home Screen; on Android, Chrome offers Install app. It opens full screen with its own icon (`static/icons/icon.svg`, rendered to PNG sizes). A small service worker (`static/sw.js`) caches the content-hashed static files. Pages always load from the network, because lists are live, and when the network is gone an offline screen shows instead.

## Deploying

- Behind nginx, turn off buffering for the stream: `proxy_buffering off;` (the app also sends `X-Accel-Buffering: no`). Use HTTPS so cookies get the `Secure` flag.
- Docker:
  ```sh
  docker build -t gifts .
  docker run -d --name gifts --restart unless-stopped -p 8095:8080 -v gifts-data:/data gifts
  docker logs gifts | grep 'Admin setup'   # one-time link to create the admin password
  ```
  The container runs as a non-root user, has a built-in health check, and keeps everything (database, uploads, API key) in the `/data` volume.
- Automated: on the server, clone the repo and run `./deploy.sh` (from a webhook on each push; e.g. [adnanh/webhook](https://github.com/adnanh/webhook) checking GitHub's `X-Hub-Signature-256`, then `./deploy.sh >> /var/log/gifts-deploy.log`). It pulls `main`, builds the image, swaps the container, waits for the health check and rolls back to the previous image if the new one fails. Data, settings and the API key live in the volume, so they survive every deploy. Settings via env: `PORT` (default 8095), `BIND`, `VOLUME`, `BRANCH`, `SKIP_PULL=1`.
- Behind Traefik or a Cloudflare Tunnel: have the proxy pass `X-Forwarded-Proto` (trust the tunnel in Traefik's `forwardedHeaders.trustedIPs`) so the app knows it is served over HTTPS and builds `https://` share links.
