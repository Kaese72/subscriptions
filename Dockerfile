# syntax=docker/dockerfile:1
# Build
FROM --platform=$BUILDPLATFORM docker.io/golang:1.26-alpine AS builder
ARG TARGETOS TARGETARCH
WORKDIR /workspace
COPY . .
# We must run with CGO_ENABLED=0 because otherwise the alpine container wont be able to launch it unless we install more packages
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -o subscription-service

FROM alpine:latest
WORKDIR /root/
COPY --from=builder /workspace/subscription-service ./
EXPOSE 8080 8081 8090
# The daily job runs the same image with the argument "daily-job".
ENTRYPOINT ["./subscription-service"]
CMD ["api"]
