FROM golang:1.27-alpine AS build
ENV GO111MODULE=on
ENV CGO_ENABLED=0

RUN mkdir -p -m 1777 /tmp && apk add git make openssl

WORKDIR /go/src/github.com/karthick-kk/k8s-mutate-webhook-addca
ADD . .
# RUN make test
RUN make app

FROM scratch
WORKDIR /app
COPY --from=build /go/src/github.com/karthick-kk/k8s-mutate-webhook-addca/kubetrust .
# SSL certificates are mounted at runtime via Kubernetes secrets
# (chart: webhook-certs secret → /etc/webhook/certs; set TLS_CERT_FILE / TLS_KEY_FILE
# to point at any mounted location — nothing sensitive is baked into this image)
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
CMD ["/app/kubetrust"]
