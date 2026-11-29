# ---- build ----
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum* ./
COPY . .
RUN go mod tidy && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/filetolink .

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
