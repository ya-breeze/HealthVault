FROM golang:1.26.12@sha256:5f240956f965ebed294243ca174e775f8357e25d3a7bce8923d69c0909b08f7f AS builder
WORKDIR /app
# kin-core is not on the public Go proxy past v0.1.0. Fetch it straight from
# its repository on LAN Forgejo, which serves it without credentials. The
# build runs at home (the vm-deploy-trusted runner), so the LAN is reachable.
# Never add a token here.
ARG FORGEJO_BASE_URL=http://192.168.1.54:8895
ENV GOPRIVATE=github.com/ya-breeze/kin-core
RUN git config --global url."${FORGEJO_BASE_URL}/public/kin-core".insteadOf "https://github.com/ya-breeze/kin-core"
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# sqlite_fts5 enables SQLite's FTS5 module in mattn/go-sqlite3; the USDA food
# index is an FTS5 virtual table and fails at runtime without it.
RUN CGO_ENABLED=1 GOOS=linux go build -tags sqlite_fts5 -o /hcw ./cmd/

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y ca-certificates curl sqlite3 && rm -rf /var/lib/apt/lists/*
COPY --from=builder /hcw /hcw
EXPOSE 8080
CMD ["/hcw", "server"]
