# Builds the relay server. Set RELAY_TOKEN in your host's environment settings.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /relay ./cmd/relay

FROM gcr.io/distroless/static:nonroot
COPY --from=build /relay /relay
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/relay"]
