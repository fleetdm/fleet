# One-off seeding job for the temporary dashboard QA environment.
FROM golang:1.27.4-alpine3.23 AS build
ARG TAG
RUN apk add --no-cache git
RUN git clone -b $TAG --depth=1 --no-tags --no-recurse-submodules https://github.com/fleetdm/fleet.git /src
RUN cd /src && CGO_ENABLED=0 go build -o /out/charts-backfill ./tools/charts-backfill

FROM alpine:3.23
RUN apk add --no-cache mysql-client mariadb-connector-c
COPY --from=build /out/charts-backfill /usr/local/bin/charts-backfill
COPY seed.sh /usr/local/bin/seed.sh
CMD ["/usr/local/bin/seed.sh"]
