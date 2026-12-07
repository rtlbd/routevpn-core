# syntax=docker/dockerfile:1
#
# The edge image: the official nginx image with the dashboard's static build
# at /usr/share/routevpn-web. The nginx configuration is not baked in; compose
# mounts configs/nginx (see compose.yaml and ADR-0029).

ARG NODE_VERSION=22
ARG NGINX_IMAGE=nginx:1.31.10-alpine3.24

FROM node:${NODE_VERSION}-alpine AS build
WORKDIR /web
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY . .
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
# (docker.yml fails on fixable HIGH/CRITICAL findings).
RUN apk upgrade --no-cache
COPY --from=build /web/dist /usr/share/routevpn-web
