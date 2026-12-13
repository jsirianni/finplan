# Include the public CA bundle for HTTPS identity providers and database TLS.
FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETARCH
COPY --chmod=0555 linux_${TARGETARCH}/finplan /finplan
COPY --chown=65532:65532 rootfs/ /
USER 65532:65532
ENV FINPLAN_BIND=0.0.0.0 FINPLAN_PORT=8080 FINPLAN_PUBLIC_URL=http://127.0.0.1:8080 FINPLAN_DB_PATH=/data/finplan.db
EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["/finplan"]
