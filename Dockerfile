# govips needs cgo + libvips, so the server is built from this file, not auto-detected.
FROM golang:1.26-trixie AS build
RUN apt-get update && apt-get install -y --no-install-recommends libvips-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -trimpath -o /out/server .

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends libvips42t64 ca-certificates tzdata && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/server /usr/local/bin/server
WORKDIR /app
USER nobody
CMD ["server"]
