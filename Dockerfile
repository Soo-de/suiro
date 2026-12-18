# One image holds every program; the chart picks one per pod by command.
# Docker Hub official images come from its ECR Public mirror, all pinned by digest.

FROM --platform=$BUILDPLATFORM public.ecr.aws/docker/library/node:22-slim@sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070 AS ui
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY VERSION /src/VERSION
COPY internal/api/openapi.yaml /src/internal/api/openapi.yaml
COPY ui/ ./
# The UI reads the version without the leading v; empty keeps the VERSION file.
ARG VERSION=
RUN SUIRO_VERSION="${VERSION#v}" npm run build

# Native build stage: `go tool buf` has to run on the build platform.
FROM public.ecr.aws/docker/library/golang:1.27.2@sha256:820153096fda4de6ac1b7194d12e416b7dd8f4e9a33d17e0345b111b945162d8 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY tools/go.mod tools/go.sum tools/
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod download -modfile=tools/go.mod
COPY . .
COPY --from=ui /src/ui/dist/app ui/dist/app
ARG VERSION=
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    make build ${VERSION:+VERSION=$VERSION}

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /src/bin/ /usr/local/bin/
# The licence notices of what the server ships to browsers.
COPY THIRD_PARTY_NOTICES.md /usr/share/doc/suiro/
USER 65532:65532
CMD ["/usr/local/bin/server"]
