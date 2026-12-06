FROM golang:1.26.7-alpine AS builder
WORKDIR /app
ENV GOWORK=off
COPY pkg/api/ ./pkg/api/
COPY services/frontend/ ./services/frontend/
WORKDIR /app/services/frontend
RUN go mod download
RUN go run github.com/a-h/templ/cmd/templ@v0.3.1020 generate -path ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -o /app/service ./cmd

FROM alpine:3.23
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=builder /app/service ./service
COPY services/frontend/internal/static/ ./internal/static/
USER app
EXPOSE 3001
CMD ["./service"]
