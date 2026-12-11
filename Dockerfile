FROM golang:1.26.6-alpine3.24 AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /tarvik ./cmd/tarvik

FROM alpine:3.24

RUN apk --no-cache add ca-certificates curl && \
    addgroup -S tarvik && adduser -S tarvik -G tarvik

WORKDIR /app
COPY --from=builder /tarvik /app/tarvik

USER tarvik

EXPOSE 8000

ENTRYPOINT ["/app/tarvik"]
CMD ["serve"]
