FROM --platform=$BUILDPLATFORM golang:1.27.4 AS builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags='-s -w' -o /controller ./cmd/storage-autoresize-controller
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /controller /controller
USER 65532:65532
ENTRYPOINT ["/controller"]
