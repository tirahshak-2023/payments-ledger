# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine AS build
WORKDIR /src
# Dependencies change less often than code, so cache them in their own layer.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/payments-ledger .

# No shell or package manager, and the process does not run as root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/payments-ledger /payments-ledger
EXPOSE 8080
ENTRYPOINT ["/payments-ledger"]
