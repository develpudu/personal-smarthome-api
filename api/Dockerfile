FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/smarthome-api ./cmd/smarthome-api

FROM alpine:3.22
RUN apk add --no-cache ca-certificates ffmpeg tzdata
COPY --from=build /out/smarthome-api /usr/local/bin/smarthome-api
EXPOSE 8554 8080 8000/udp 8001/udp
ENTRYPOINT ["smarthome-api"]
CMD ["stream"]
