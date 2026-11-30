# ---- build ----
FROM golang:1.25-alpine AS build
ENV GOTOOLCHAIN=auto GOFLAGS=-mod=mod CGO_ENABLED=0
WORKDIR /src
COPY . .
# -mod=mod resolves + records deps while building (no separate `go mod tidy` step)
RUN go build -trimpath -ldflags="-s -w" -o /out/filetolink .

# ---- run ----
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 app
WORKDIR /app
COPY --from=build /out/filetolink /app/filetolink
RUN mkdir -p /app/sessions && chown -R app:app /app
USER app
EXPOSE 8080
ENV PORT=8080 GOMAXPROCS=2 GOGC=75
CMD ["/app/filetolink"]
