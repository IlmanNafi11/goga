# Goga: single-binary gateway. Multi-stage: build static Go binary, ship it in
# a minimal runtime. CGO is off (modernc.org/sqlite), so the binary is static.
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/goga ./cmd/goga
# Docker seeds an empty named volume with the mount point's ownership, so
# /data must exist here already owned by the nonroot user (uid 65532).
RUN mkdir -p /out/data && chown 65532:65532 /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/goga /usr/local/bin/goga
COPY --from=build --chown=65532:65532 /out/data /data
# Data lives on a volume; the DB and its WAL files are created there.
VOLUME ["/data"]
ENV GOGA_ADDR=0.0.0.0:8080 \
    GOGA_DB=/data/goga.db
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/goga"]
