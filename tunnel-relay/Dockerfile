ARG ALPINE_VERSION=3.24

FROM node:24-alpine${ALPINE_VERSION} AS dependencies
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --ignore-scripts --no-audit --no-fund

FROM alpine:${ALPINE_VERSION}
WORKDIR /app
COPY --from=dependencies /usr/local/bin/node /usr/local/bin/docker-entrypoint.sh /usr/local/bin/
COPY --from=dependencies /app/node_modules ./node_modules
COPY src ./src
COPY public ./public

RUN apk add --no-cache libstdc++ libatomic \
    && addgroup -g 1000 node \
    && adduser -u 1000 -G node -s /bin/sh -D node \
    && mkdir -p /var/lib/bothouse-relay \
    && chown node:node /var/lib/bothouse-relay \
    && chmod 0700 /var/lib/bothouse-relay
USER node
ENV RELAY_BIND=0.0.0.0 PORT=4321 RELAY_DB=/var/lib/bothouse-relay/relay.sqlite
EXPOSE 4321
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s \
    CMD ["node", "-e", "fetch('http://127.0.0.1:' + process.env.PORT + '/healthz').then(r => process.exit(r.status === 200 ? 0 : 1), () => process.exit(1))"]
ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["node", "src/main.mjs"]
