FROM golang:1.22 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/lidmo-chatwoot ./cmd/lidmo-chatwoot \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/provision ./cmd/provision \
 && mkdir /out/data

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/lidmo-chatwoot /lidmo-chatwoot
COPY --from=build /out/provision /provision
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV STORE_PATH=/data/lidmo-chatwoot.db
VOLUME /data
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/lidmo-chatwoot"]
