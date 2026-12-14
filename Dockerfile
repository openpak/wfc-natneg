FROM --platform=$BUILDPLATFORM golang:1.26-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=vendor -trimpath -o /out/wwfc .
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
LABEL org.opencontainers.image.source="https://github.com/openpak/wfc-natneg"
RUN apk add --no-cache ca-certificates && addgroup -S app && adduser -S -G app app
WORKDIR /app
COPY --from=build /out/wwfc /usr/local/bin/wwfc
COPY --chown=app:app config.template.xml entrypoint.sh motd.txt ./
RUN chmod +x entrypoint.sh && mkdir -p /app/logs /app/state && chown -R app:app /app
USER app
EXPOSE 20204 27901/udp
ENTRYPOINT ["/app/entrypoint.sh"]
