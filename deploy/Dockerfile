# One recipe for every service. All binaries are compiled in one shared stage,
# and each image receives only its own.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY . .
# With a vendor directory (see "make up") the build needs no network.
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ \
      ./cmd/flight ./cmd/hotel ./cmd/conference ./cmd/tpm ./cmd/ui && mkdir /data

FROM scratch
ARG SERVICE
COPY --from=build /out/${SERVICE} /app
COPY --from=build --chown=65532:65532 /data /data
USER 65532:65532
ENTRYPOINT ["/app"]
