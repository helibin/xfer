ARG BUILD_IMAGE=golang:1.27.3-bookworm
FROM ${BUILD_IMAGE} AS build
WORKDIR /src
# Compilation uses the patched, fixed Go toolchain.
ENV GOTOOLCHAIN=go1.27.4
ARG GOPROXY=https://proxy.golang.org,direct
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /registry-sync ./cmd/registry-sync && mkdir /data

FROM scratch
ARG VERSION=1.3.2
ARG REVISION=unknown
LABEL org.opencontainers.image.title="registry-sync" \
      org.opencontainers.image.version=$VERSION \
      org.opencontainers.image.revision=$REVISION
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /registry-sync /registry-sync
COPY --from=build --chown=65532:65532 /data /var/lib/registry-sync
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/registry-sync"]
CMD ["serve"]
