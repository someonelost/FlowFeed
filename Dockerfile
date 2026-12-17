# Advanced source-image path. Run the verified frontend build first.
# The normal Compose path uses Dockerfile.runtime and the unified build manifest.
FROM golang:1.27 AS build
WORKDIR /src
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN test -s web/dist/build-manifest.json
RUN CGO_ENABLED=0 go build -trimpath -o /out/api ./cmd/api && CGO_ENABLED=0 go build -trimpath -o /out/worker ./cmd/worker && CGO_ENABLED=0 go build -trimpath -o /out/dispatcher ./cmd/dispatcher && CGO_ENABLED=0 go build -trimpath -o /out/consumer ./cmd/consumer && CGO_ENABLED=0 go build -trimpath -o /out/migrate ./cmd/migrate && CGO_ENABLED=0 go build -trimpath -o /out/replay ./cmd/replay && CGO_ENABLED=0 go build -trimpath -o /out/maintenance ./cmd/maintenance
FROM alpine:3.23
RUN apk add --no-cache ffmpeg
RUN addgroup -S strata && adduser -S -G strata strata && mkdir -p /data/media && chown strata:strata /data/media
COPY --from=build /out/ /usr/local/bin/
USER strata
WORKDIR /data
EXPOSE 8080
CMD ["api"]
