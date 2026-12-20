FROM golang:1.27.1-alpine AS build
WORKDIR /src
RUN apk add --no-cache git ca-certificates
COPY go.mod ./
RUN go mod download
COPY . .
RUN go mod tidy
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/erpncrm .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=build /out/erpncrm /app/erpncrm
COPY schema.sql /app/schema.sql
COPY web /app/web
EXPOSE 8080
USER 10001:10001
ENTRYPOINT ["/app/erpncrm"]
