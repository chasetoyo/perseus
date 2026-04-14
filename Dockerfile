# Build stage
FROM golang:1.26-alpine AS builder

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
RUN CGO_ENABLED=0 GOOS=linux go build -a -installsuffix cgo -o perseus ./cmd/api

# Final stage
FROM alpine:latest

# Install required packages
RUN apk --no-cache add ca-certificates tzdata

# Set the working directory
WORKDIR /app

# Copy the binary from builder
COPY --from=builder /app/perseus .

# Copy config files
COPY .env .

# Expose the application port
EXPOSE 8080

# Command to run the application
CMD ["/app/perseus"]
