# syntax=docker/dockerfile:1
#
# The edge image: imzami/nginx (Alpine nginx, runs as nginx, UID 101) with the
# dashboard's static build
# at /usr/share/routevpn-web. The nginx configuration is not baked in; compose
# mounts configs/nginx (see compose.yaml and ADR-0029).

ARG NODE_VERSION=22
ARG NGINX_IMAGE=imzami/nginx:latest

FROM node:${NODE_VERSION}-alpine AS build
WORKDIR /web
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY . .
# The release tag goes into the bundle (account menu, update banner) and
# dist/version.json; declared after the copy so the npm layer stays cached.
ARG VERSION=dev
ENV ROUTEVPN_VERSION=$VERSION
RUN npm run build

FROM ${NGINX_IMAGE}
ARG VERSION=dev
ARG COMMIT=unknown
LABEL org.opencontainers.image.title="routevpn-web" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.description="RouteVPN edge proxy with the web dashboard" \
      org.opencontainers.image.source="https://github.com/rtlbd/routevpn-core"
# Take the Alpine security fixes published since the base image was built
# (docker.yml fails on fixable HIGH/CRITICAL findings). The base image runs
# as UID 101: root only for the upgrade, then back.
USER root
RUN apk upgrade --no-cache
COPY --from=build /web/dist /usr/share/routevpn-web
USER 101:101
