# Image for balena: the same as deploy/docker/Dockerfile, but built natively. The balena
# builders build on the architecture of the fleet and do not set BUILDPLATFORM, which the
# cross-compiling Dockerfile needs.
#   docker build --build-arg PROGRAM=simple-sc -f deploy/balena/Dockerfile .
# The balena builders pass no build arguments: without VERSION the version is the
# "version" of balena.yml.

FROM golang:1.26-alpine AS build
ARG PROGRAM=simple-sc
ARG VERSION=
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN v="$VERSION"; \
    [ -n "$v" ] || v=$(sed -n 's/^version://p' balena.yml | tr -d ' "\r'); \
    CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/michaburger/simple-sc-ac/internal/common/buildinfo.Version=${v:-dev}" \
    -o /out/app ./cmd/$PROGRAM

# Runs as root on purpose: balena volumes are owned by root. No shell, no package manager.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/app /app
ENV SSCAC_DATA_DIR=/data
VOLUME /data
ENTRYPOINT ["/app"]
