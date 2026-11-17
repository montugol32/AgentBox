FROM alpine:3.22

RUN apk add --no-cache build-base \
    && mkdir -p /workspace \
    && chown 65534:65534 /workspace

WORKDIR /workspace
USER 65534:65534

CMD ["sleep", "600"]