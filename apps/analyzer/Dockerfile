# The analyzer's image: one static Go binary on distroless (no shell, no package manager), as a non-root user.
# Build:  docker buildx build --platform linux/amd64 --build-arg GIT_COMMIT=abc1234 -t aiops-analyzer apps/analyzer
# CI builds and pushes it: .github/workflows/analyzer-image.yml (ghcr.io/<owner>/<repo>/analyzer:<git sha>).

# --- Build ---------------------------------------------------------------------------------------------------------
# The Go version follows go.mod's (Dependabot keeps this tag current: .github/dependabot.yml)
FROM golang:1.27-trixie AS build
WORKDIR /src
# The modules first, in their own layer: a code change does not download them again
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG GIT_COMMIT=dev
# CGO off: a static binary that needs no C library (distroless static has none).
# -trimpath: no build machine paths in the binary; -s -w: no symbol table (smaller).
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags "-s -w -X github.com/SziNo/aiops-platform-template/apps/analyzer/internal/version.Commit=${GIT_COMMIT}" \
    -o /out/analyzer ./cmd/analyzer

# --- Run -----------------------------------------------------------------------------------------------------------
# distroless static, the nonroot variant: user 65532, CA certificates (Bedrock's HTTPS), time zones, nothing else
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/analyzer /analyzer
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/analyzer"]
CMD ["serve"]
