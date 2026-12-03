FROM golang:1.27.4-alpine3.23@sha256:146e3b9c7c1e2ec3d3f5348c8a686151a75e1976e50efac9fc022ebe446a9a82
ARG TAG
# fleetctl runs the GitOps applies, so it's built from the ref the load test's Fleet runs, as a customer's CI would use
# the server's version. The driver itself may live on another branch.
ARG FLEETCTL_TAG=$TAG
RUN apk add git
# The commit each ref points at, so the clones below rebuild when a branch moves instead of reusing a cached layer.
ADD https://api.github.com/repos/fleetdm/fleet/commits/$TAG /tmp/driver-ref.json
RUN git clone -b $TAG --depth=1 --no-tags --progress --no-recurse-submodules https://github.com/fleetdm/fleet.git
RUN cd /go/fleet && go build -o /go/bin/driver ./tools/loadtest/qa/driver
ADD https://api.github.com/repos/fleetdm/fleet/commits/$FLEETCTL_TAG /tmp/fleetctl-ref.json
RUN git clone -b $FLEETCTL_TAG --depth=1 --no-tags --progress --no-recurse-submodules https://github.com/fleetdm/fleet.git /go/fleetctl-src \
  && cd /go/fleetctl-src \
  && go build -o /go/bin/fleetctl -ldflags "-X github.com/fleetdm/fleet/v4/server/version.version=$FLEETCTL_TAG -X github.com/fleetdm/fleet/v4/server/version.branch=$FLEETCTL_TAG -X github.com/fleetdm/fleet/v4/server/version.revision=$(git rev-parse HEAD)" ./cmd/fleetctl

FROM alpine:3.23.8@sha256:5c216c9767869f6ec7c4718977601d52f087c5c7bf2fdfb198e403f6b48ec40d
LABEL maintainer="Fleet Developers"

# aws-cli fetches the private GitOps bundle from S3 at start.
RUN apk update && apk upgrade && apk add --no-cache ca-certificates aws-cli
RUN addgroup -S driver && adduser -S driver -G driver

COPY --from=0 /go/bin/driver /go/bin/fleetctl /usr/local/bin/
COPY --from=0 /go/fleet/tools/loadtest/qa/scenarios/ /scenarios/
COPY --from=0 /go/fleet/tools/loadtest/qa/profiles/ /profiles/
COPY activity-driver-entrypoint.sh /usr/local/bin/activity-driver-entrypoint.sh

USER driver
WORKDIR /home/driver
ENTRYPOINT ["/usr/local/bin/activity-driver-entrypoint.sh"]
