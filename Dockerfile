FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY examples ./examples
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags='-s -w' -o /out/nextbuf ./cmd/nextbuf
RUN mkdir -p /out/state/data /out/state/uploads
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    mkdir -p /out/notices/go/stdlib /out/notices/assets; \
    cp /usr/local/go/LICENSE /usr/local/go/PATENTS /out/notices/go/stdlib/; \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' ./cmd/nextbuf > /tmp/nextbuf-modules; \
    sort -u /tmp/nextbuf-modules | while read -r module directory; do \
      [ -n "$module" ] || continue; \
      mkdir -p "/out/notices/go/$module"; \
      license="$directory/LICENSE"; \
      if [ ! -f "$license" ]; then license="$directory/LICENSE.txt"; fi; \
      cp "$license" "/out/notices/go/$module/"; \
      if [ -f "$directory/PATENTS" ]; then cp "$directory/PATENTS" "/out/notices/go/$module/"; fi; \
    done; \
    cp internal/forum/avatars/LICENSE /out/notices/assets/wave-avatars.LICENSE; \
    cp internal/themes/default/static/avatars/ATTRIBUTION.md /out/notices/assets/dicebear-avatars.md; \
    cp internal/forum/media/fonts/*OFL*.txt internal/themes/default/static/fonts/*OFL*.txt \
      internal/themes/default/static/tabler-icons.LICENSE.txt /out/notices/assets/

FROM alpine:3.23
LABEL org.opencontainers.image.source="https://github.com/Xwordsman/nextbuf" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/nextbuf /usr/local/bin/nextbuf
COPY --from=build --chown=65532:65532 /out/state/ /app/
COPY --from=build /out/notices/ /usr/share/doc/nextbuf/third-party/
COPY LICENSE NOTICE /usr/share/doc/nextbuf/

USER 65532:65532
ENV NEXTBUF_ADDR=0.0.0.0:8223
EXPOSE 8223
ENTRYPOINT ["/usr/local/bin/nextbuf"]
CMD ["serve"]
