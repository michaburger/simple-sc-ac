# Image for balena: the same as deploy/docker/Dockerfile, but built natively. The balena
# builders build on the architecture of the fleet and do not set BUILDPLATFORM, which the
# cross-compiling Dockerfile needs.
#   docker build --build-arg PROGRAM=simple-sc -f deploy/balena/Dockerfile .

FROM golang:1.26-alpine AS build
ARG PROGRAM=simple-sc
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/michaburger/simple-sc-ac/internal/common/buildinfo.Version=$VERSION" \
    -o /out/app ./cmd/$PROGRAM

# Runs as root on purpose: balena volumes are owned by root. No shell, no package manager.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/app /app
ENV SSCAC_DATA_DIR=/data
VOLUME /data
ENTRYPOINT ["/app"]
