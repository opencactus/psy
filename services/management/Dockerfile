FROM golang:1.26.7-alpine AS builder
WORKDIR /app
ENV GOWORK=off
COPY pkg/api/ ./pkg/api/
COPY services/management/ ./services/management/
COPY services/frontend/internal/static/ ./services/frontend/internal/static/
WORKDIR /app/services/management
RUN go mod download
RUN go run github.com/a-h/templ/cmd/templ@v0.3.1020 generate -path ./cmd
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -o /app/service ./cmd

FROM alpine:3.23
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN addgroup -S -g 10001 app && adduser -S -u 10001 -G app app \
    && install -d -o app -g app -m 0750 /var/lib/psy/service-images
WORKDIR /app
COPY --from=builder /app/service ./service
COPY --from=builder /app/services/frontend/internal/static ./internal/static
USER app
EXPOSE 3003
CMD ["./service"]
