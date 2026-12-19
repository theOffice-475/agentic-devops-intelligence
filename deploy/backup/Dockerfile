FROM postgres:17-alpine

RUN apk add --no-cache aws-cli

COPY backup.sh /usr/local/bin/project-one-backup
RUN chmod 0555 /usr/local/bin/project-one-backup

USER postgres
ENTRYPOINT ["/usr/local/bin/project-one-backup"]
