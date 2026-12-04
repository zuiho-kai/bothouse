FROM node:24-alpine
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --ignore-scripts --no-audit --no-fund
COPY src ./src
COPY public ./public

RUN mkdir -p /var/lib/bothouse-relay \
    && chown node:node /var/lib/bothouse-relay \
    && chmod 0700 /var/lib/bothouse-relay
USER node
ENV RELAY_BIND=0.0.0.0 PORT=4321 RELAY_DB=/var/lib/bothouse-relay/relay.sqlite
EXPOSE 4321
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s \
    CMD ["node", "-e", "fetch('http://127.0.0.1:' + process.env.PORT + '/healthz').then(r => process.exit(r.status === 200 ? 0 : 1), () => process.exit(1))"]
CMD ["node", "src/main.mjs"]
