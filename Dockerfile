# Build
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Static binary: the runtime image has no libc.
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /bin/swarmd ./cmd/swarmd

# Run
FROM alpine:3.21
RUN adduser -D -u 10001 swarm
COPY --from=build /bin/swarmd /usr/local/bin/swarmd
USER swarm
EXPOSE 8080
# Entity count is set per-deployment so a small machine is not asked to
# simulate a million; see fly.toml.
ENTRYPOINT ["swarmd"]
