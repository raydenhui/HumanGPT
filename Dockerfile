FROM golang:1.24-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/humangpt ./cmd/humangpt \
    && mkdir -p /data

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/humangpt /humangpt
COPY --from=builder --chown=65532:65532 /data /data

ENV HOST=0.0.0.0 \
    PORT=8000 \
    DB_PATH=/data/humangpt.db

EXPOSE 8000
VOLUME ["/data"]

ENTRYPOINT ["/humangpt"]
CMD ["serve"]
