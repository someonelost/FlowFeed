FROM golang:1.27 AS build
WORKDIR /src
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/api ./cmd/api && CGO_ENABLED=0 go build -trimpath -o /out/worker ./cmd/worker && CGO_ENABLED=0 go build -trimpath -o /out/dispatcher ./cmd/dispatcher && CGO_ENABLED=0 go build -trimpath -o /out/consumer ./cmd/consumer && CGO_ENABLED=0 go build -trimpath -o /out/migrate ./cmd/migrate && CGO_ENABLED=0 go build -trimpath -o /out/replay ./cmd/replay
FROM alpine:3.23
RUN addgroup -S flowfeed && adduser -S -G flowfeed flowfeed && mkdir -p /data/media && chown flowfeed:flowfeed /data/media
COPY --from=build /out/ /usr/local/bin/
USER flowfeed
WORKDIR /data
EXPOSE 8080
CMD ["api"]
