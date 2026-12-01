FROM node:26-alpine AS build
WORKDIR /app
RUN corepack enable
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN --mount=type=cache,id=pnpm-store,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile
COPY . .
# The release this image is built from, shown beside the name in the panel (the release workflow passes
# the tag's version; any other build is "dev"). Only a version-like value is accepted into the bundle.
ARG VERSION=dev
RUN case "$VERSION" in *[!0-9A-Za-z.+-]*|'') echo "invalid VERSION: $VERSION" >&2; exit 1;; esac \
    && pnpm run build --configuration production --define "PF_VERSION='$VERSION'" \
    && mkdir /out \
    && cp -r "$(dirname "$(find dist -name index.html | head -1)")"/. /out/

FROM nginxinc/nginx-unprivileged:1.27-alpine
# The SPA calls relative /api/* paths, so nginx proxies them to the backend.
# The template is rendered by the image entrypoint (envsubst) into conf.d/default.conf at startup.
ENV API_UPSTREAM=http://api:8080
COPY nginx.conf.template /etc/nginx/templates/default.conf.template
COPY --from=build /out/ /usr/share/nginx/html/
USER 101
EXPOSE 8080
