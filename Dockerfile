FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/relayguard ./cmd/relayguard

FROM alpine:3.20
RUN adduser -D -u 10001 app
COPY --from=build /out/relayguard /usr/local/bin/relayguard
COPY config /etc/relayguard
USER app
EXPOSE 8080
ENTRYPOINT ["relayguard", "-config", "/etc/relayguard/relayguard.json"]
