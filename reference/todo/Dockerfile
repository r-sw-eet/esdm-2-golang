FROM golang:1.27 AS build
WORKDIR /app
# Shared build hosts: a parallel link storm stalls them, so cap the jobs (override with --build-arg).
ARG GOFLAGS=-p=4
ENV GOFLAGS=${GOFLAGS}
# The event store: empty for EventSourcingDB, postgres for PostgreSQL.
ARG TAGS=
# Fetch the modules once in their own layer, so a model change rebuilds only the app.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -tags "${TAGS}" -trimpath -ldflags="-s -w" -o /out/app .

FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/app /usr/local/bin/app
# One binary: `ops` is the repair CLI, the same program called by that name.
RUN ln -s /usr/local/bin/app /usr/local/bin/ops
EXPOSE 8080
CMD ["app"]
