## DEV BUILD
FROM golang:1.27-bookworm AS dev-base
RUN groupadd -g 1000 myuser && \
  useradd -u 1000 -g 1000 -m myuser
USER myuser
RUN go install github.com/air-verse/air@latest

FROM dev-base AS dev-code
USER myuser
WORKDIR /home/myuser/app
COPY ./go.mod ./go.sum ./
RUN go mod download

FROM dev-code AS dev
USER myuser
WORKDIR /home/myuser/app
CMD ["air"]

## PROD BUILD
FROM golang:1.27-bookworm AS builder
RUN groupadd -g 1000 myuser && \
  useradd -u 1000 -g 1000 -m myuser
WORKDIR /home/myuser/app
COPY . .
RUN chown -R myuser:myuser .
USER myuser
RUN go mod download && go run ./tools/assetbuilder/ && CGO_ENABLED=0 go build -o /go/bin/app ./cmd/movieswithfriends/ 

FROM gcr.io/distroless/static-debian12:nonroot AS prod
# Links the package on ghcr.io to this repository
LABEL org.opencontainers.image.source=https://github.com/jm96441n/movieswithfriends
COPY --from=builder /etc/passwd /etc/passwd
COPY --from=builder /etc/group /etc/group
USER myuser
COPY --from=builder /go/bin/app /
CMD ["/app"]
