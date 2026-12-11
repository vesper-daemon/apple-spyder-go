FROM golang:1.24-alpine AS builder

WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/apple-spyder ./cmd/apple-spyder

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=builder /out/apple-spyder /usr/local/bin/apple-spyder

RUN mkdir -p /app/data
VOLUME ["/app/data"]

EXPOSE 8888

ENTRYPOINT ["apple-spyder"]
