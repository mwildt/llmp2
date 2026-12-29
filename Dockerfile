FROM golang:1.27.5 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/llmp2 ./cmd/llmp2 \
    && install -d -m 0755 -o 65532 -g 65532 /out/data

FROM scratch

COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/llmp2 /llmp2
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /src/web /web

ENV LLMP2_DATA_DIR=/data \
    LLMP2_WEB_DIR=/web \
    SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt

WORKDIR /data
USER 65532:65532
EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["/llmp2"]
