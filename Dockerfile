# syntax=docker/dockerfile:1

FROM node:26.15.0-alpine3.25 AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27.5-alpine3.25 AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
COPY api/ ./api/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/siftd ./cmd/siftd \
  && mkdir -p /out/data/spool

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=go-builder /out/siftd /usr/local/bin/siftd
COPY --from=go-builder --chown=65532:65532 /out/data /data
COPY --from=web-builder /src/web/dist /srv/web

USER nonroot:nonroot
ENV SIFT_STATIC_DIR=/srv/web \
    SIFT_DB=/data/sift.db \
    SIFT_SPOOL=/data/spool \
    SIFT_CORS_ORIGIN=*

EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/siftd"]
