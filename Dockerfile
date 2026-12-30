# Build stage
FROM golang:1.27-alpine AS builder

# Set the working directory
WORKDIR /app

# Install git and required tools for build
RUN apk add --no-cache git gcc musl-dev

# Copy go mod and sum files
COPY go.mod go.sum ./

# Download all dependencies
RUN go mod download

# Copy the source code
COPY . .

# Build the application
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o perseus ./cmd/api

# Final stage. Pinned (not :latest) so a rebuild can't silently change the base.
FROM alpine:3.25

# Install required packages
# The upgrade pulls in security fixes released after the base image was built.
RUN apk --no-cache upgrade \
    && apk --no-cache add ca-certificates tzdata \
    && addgroup -S app && adduser -S -G app app

# Set the working directory
WORKDIR /app

# Copy the binary from builder
COPY --from=builder /app/perseus .

# Config is injected at runtime via environment variables (see docker-compose.yml).
# Never copy .env into the image: anything in an image layer is retrievable by anyone with pull access.

# Expose the application port
EXPOSE 8080

# Run unprivileged: a compromised process shouldn't be root in the container.
USER app

# Command to run the application
CMD ["/app/perseus"]
