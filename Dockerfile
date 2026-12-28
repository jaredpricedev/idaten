# syntax=docker/dockerfile:1
# Every base image is an argument, so an air-gapped build points them at the internal registry.
ARG NODE_IMAGE=registry.access.redhat.com/ubi9/nodejs-22:latest
ARG GO_IMAGE=docker.io/library/golang:1.27
ARG RUNTIME_IMAGE=registry.access.redhat.com/ubi9/ubi-micro:latest
ARG CERTS_IMAGE=registry.access.redhat.com/ubi9/ubi-minimal:latest

FROM ${NODE_IMAGE} AS web
USER 0
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY . .
COPY --from=web /src/web/dist ./web/dist
ARG VERSION=dev
# Dependencies are vendored: no module proxy needed. GOFIPS140 links the CMVP-validated Go Cryptographic Module and
# turns FIPS 140-3 mode on by default; "fips140=only" in GODEBUG would also refuse non-approved algorithms.
RUN CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS="-mod=vendor -trimpath" GOFIPS140=v1.0.0 \
    go build -ldflags "-s -w -X main.version=${VERSION}" -o /muster ./cmd/muster

FROM ${CERTS_IMAGE} AS certs

FROM ${RUNTIME_IMAGE}
ARG VERSION=dev
LABEL org.opencontainers.image.title="muster" org.opencontainers.image.version="${VERSION}" io.k8s.description="Team messaging with Jira, playbooks and pages"
COPY --from=certs /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem /etc/pki/tls/certs/ca-bundle.crt
COPY --from=build /muster /usr/local/bin/muster
USER 10001:10001
EXPOSE 8080 9090
ENTRYPOINT ["/usr/local/bin/muster"]
CMD ["serve"]
