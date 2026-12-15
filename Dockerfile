FROM golang:1.27-alpine AS build
WORKDIR /src
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/personal-smarthome-api ./cmd/personal-smarthome-api

FROM alpine:3.22
RUN apk add --no-cache ca-certificates ffmpeg tzdata
COPY --from=build /out/personal-smarthome-api /usr/local/bin/personal-smarthome-api
EXPOSE 8554 8080 8000/udp 8001/udp
ENTRYPOINT ["personal-smarthome-api"]
CMD ["stream"]
