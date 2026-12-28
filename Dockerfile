FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/burrowd ./cmd/burrowd
# An empty directory to copy below: a new volume inherits its owner.
RUN mkdir /out/data

# Has CA certificates, which ACME needs, but no shell. Runs as uid 65532.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/burrowd /usr/local/bin/burrowd
COPY --from=build --chown=65532:65532 /out/data /data
ENV BURROWD_DATA_DIR=/data
VOLUME /data
EXPOSE 80 443
ENTRYPOINT ["/usr/local/bin/burrowd"]
