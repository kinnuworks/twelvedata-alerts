FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY app ./app
COPY cmd ./cmd
COPY platform ./platform
COPY web ./web
# VERSION is the commit being built (a build argument; Railway passes the service variable).
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X tripwire/app/system.Version=${VERSION}" -o /tripwire .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /tripwire /tripwire
COPY entrypoint.sh /entrypoint.sh
ENV DB_PATH=/data/tripwire.db
EXPOSE 8080
ENTRYPOINT ["/entrypoint.sh"]
