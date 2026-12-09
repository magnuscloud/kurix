# syntax=docker/dockerfile:1

# ---- UI ----------------------------------------------------------------------
FROM node:22-alpine AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# ---- Engine ------------------------------------------------------------------
FROM golang:1.24-alpine AS build
ARG VERSION=dev
ARG COMMIT=none
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/magnuscloud/kurix/internal/version.Version=${VERSION} -X github.com/magnuscloud/kurix/internal/version.Commit=${COMMIT}" \
    -o /out/kurix ./cmd/kurix

# ---- Runtime -----------------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/kurix /usr/local/bin/kurix
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/kurix"]
CMD ["serve", "--addr", "0.0.0.0:8080"]
