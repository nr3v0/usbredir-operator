FROM registry.access.redhat.com/ubi9/nodejs-22:latest AS build
USER root
WORKDIR /usr/src/app
COPY package.json package-lock.json* ./
RUN npm ci || npm install
COPY . .
RUN npm run build

# ubi9-minimal + nginx instead of ubi9/nginx-124: same base layer as the operator image, so a
# registry that already holds the operator image only receives the small nginx + plugin layers.
FROM registry.access.redhat.com/ubi9/ubi-minimal:latest
RUN microdnf -y install nginx && microdnf clean all && \
    # Run as an arbitrary non-root UID (restricted-v2): nginx needs writable temp, log and pid dirs.
    mkdir -p /var/lib/nginx/tmp /var/log/nginx /run/nginx && \
    ln -sf /dev/stderr /var/log/nginx/error.log && ln -sf /dev/stdout /var/log/nginx/access.log && \
    chgrp -R 0 /var/lib/nginx /var/log/nginx /run /etc/nginx && \
    chmod -R g=u /var/lib/nginx /var/log/nginx /run /etc/nginx
COPY --from=build /usr/src/app/dist /usr/share/nginx/html
USER 1001
ENTRYPOINT ["nginx", "-g", "daemon off; pid /tmp/nginx.pid;"]
