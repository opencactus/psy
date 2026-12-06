FROM golang:1.26.7-alpine AS builder
WORKDIR /app
ENV GOWORK=off
COPY pkg/api/ ./pkg/api/
COPY services/provision/ ./services/provision/
WORKDIR /app/services/provision
RUN go mod download
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -o /app/service ./cmd

FROM alpine:3.23
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /app/service ./service
USER app
CMD ["./service"]
