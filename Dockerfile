FROM node:24-bookworm-slim AS studio
WORKDIR /build/studio
COPY studio/package*.json ./
RUN npm ci
COPY studio/ ./
RUN npm run build

FROM golang:1.27.4-bookworm AS backend
# libvips for asset transforms (cgo; spikes/imaging/RESULTS.md: libvips everywhere).
RUN apt-get update && apt-get install -y --no-install-recommends libvips-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY contracts/live.go contracts/live.json ./contracts/
COPY db/ ./db/
COPY internal/ ./internal/
RUN CGO_ENABLED=1 go build -trimpath -o /out/tsuzuri ./cmd/tsuzuri

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libvips42 && rm -rf /var/lib/apt/lists/* && install -d -o 65532 -g 65532 /var/lib/tsuzuri
COPY --from=backend /out/tsuzuri /usr/local/bin/tsuzuri
COPY --from=studio /build/studio/dist/ /srv/studio/
ENV STORAGE_DIR=/var/lib/tsuzuri STUDIO_DIR=/srv/studio
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["tsuzuri"]
CMD ["api"]
