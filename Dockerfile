FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY app ./app
COPY cmd ./cmd
COPY platform ./platform
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /tripwire .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /tripwire /tripwire
COPY entrypoint.sh /entrypoint.sh
ENV DB_PATH=/data/tripwire.db
EXPOSE 8080
ENTRYPOINT ["/entrypoint.sh"]
