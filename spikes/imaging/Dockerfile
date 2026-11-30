# Benchmark environment for the image-library spike: same Debian release as
# the production image, with libvips for the cgo candidate.
FROM golang:1.27.4-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends libvips-dev time && rm -rf /var/lib/apt/lists/*
WORKDIR /spike
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -o /usr/local/bin/imaging-go . \
 && CGO_ENABLED=1 go build -tags vips -o /usr/local/bin/imaging-vips .
COPY bench.sh ./
ENTRYPOINT ["bash", "bench.sh"]
