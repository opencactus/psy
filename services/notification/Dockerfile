FROM golang:1.26.7-alpine AS builder
WORKDIR /app
ENV GOWORK=off
COPY pkg/api/ ./pkg/api/
COPY services/notification/ ./services/notification/
WORKDIR /app/services/notification
RUN go mod download
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -o /app/service ./cmd

FROM alpine:3.23
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN addgroup -S app && adduser -S -G app app \
    && install -d -o app -g app -m 0750 /var/lib/psy/demo-emails
WORKDIR /app
COPY --from=builder /app/service ./service
USER app
CMD ["./service"]
