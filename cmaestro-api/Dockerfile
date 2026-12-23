# syntax=docker/dockerfile:1
# Build from the repository root (the Go workspace lives there):
#   docker build -f cmaestro-api/Dockerfile --secret id=gh_token,env=GH_TOKEN -t cmaestro-api .
# The token only needs read access to github.com/cactus-platform/cmaestro-core, a
# private module. It is mounted for one RUN and never stored in a layer.

FROM golang:1.26.3 AS build
ENV GOPRIVATE=github.com/cactus-platform/* CGO_ENABLED=0
WORKDIR /src
COPY . .
RUN --mount=type=secret,id=gh_token \
    git config --global url."https://x-access-token:$(cat /run/secrets/gh_token)@github.com/".insteadOf "https://github.com/" \
 && cd cmaestro-api && go build -trimpath -ldflags="-s -w" -o /out/cmaestro-api ./cmd/api \
 ; status=$?; rm -f /root/.gitconfig; exit $status

FROM docker:27.3.1-cli AS docker
FROM registry.k8s.io/kubectl:v1.31.2 AS kubectl
FROM node:24-slim AS node

# What the API shells out to: python3 and node (source analysis), the docker client (image
# builds against DOCKER_HOST, or docker sandbox) and kubectl (pod sandbox).
FROM python:3.12-slim
RUN useradd --uid 10001 --no-create-home --shell /usr/sbin/nologin cactus
COPY --from=docker /usr/local/bin/docker /usr/local/bin/docker
COPY --from=kubectl /bin/kubectl /usr/local/bin/kubectl
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=build /out/cmaestro-api /usr/local/bin/cmaestro-api
USER 10001
ENV HOME=/tmp PORT=8080
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/cmaestro-api"]
