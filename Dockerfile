FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/devices-api ./cmd/api

FROM alpine:3.25.0
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/devices-api /usr/local/bin/devices-api
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/devices-api"]
