# ---- build ----
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Pure-Go SQLite: no cgo, fully static binary.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /gifts .

# ---- run ----
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S gifts && adduser -S -G gifts -H gifts \
 && mkdir /data && chown gifts:gifts /data
COPY --from=build /gifts /gifts
USER gifts
# Database, uploads and settings (incl. the admin-entered API key) live in /data.
ENV DATA_DIR=/data ADDR=:8080
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/static/app.css || exit 1
ENTRYPOINT ["/gifts"]
