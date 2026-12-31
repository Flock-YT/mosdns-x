FROM --platform=$BUILDPLATFORM golang:1.26.3-bookworm@sha256:386d475a660466863d9f8c766fec64d7fdad3edac2c6a05020c09534d71edb4b AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly -trimpath \
    -ldflags "-s -w -X github.com/pmkol/mosdns-x/constant.Version=${VERSION#v} -X github.com/pmkol/mosdns-x/constant.BuildTime=$(TZ=Asia/Shanghai date +%y.%m.%d)" \
    -o /out/mosdns .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=build /out/mosdns /usr/local/bin/mosdns
COPY LICENSE /licenses/LICENSE
COPY docs/location-licenses.txt /licenses/location-licenses.txt
COPY web/static/web-licenses.md.gz /licenses/web-licenses.md.gz
WORKDIR /config
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/mosdns"]
CMD ["start", "-c", "config.yaml"]
