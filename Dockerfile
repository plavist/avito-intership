FROM golang:1.25.4 AS build-stage
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o server ./cmd/server/main.go

FROM alpine:latest
WORKDIR /
COPY --from=build-stage /build/server ./
EXPOSE 8080
ENTRYPOINT ["/server"]