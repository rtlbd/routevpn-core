# A stand-in production host for tests/deploy/deploy-test.sh: sshd and the
# tools scripts/bootstrap-server.sh and scripts/deploy-remote.sh need (age
# encrypts the backups). The test mounts the host's Docker socket, CLI and
# Compose plugin into it.
FROM ubuntu:24.04
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      openssh-server openssh-client openssl curl ca-certificates age && \
    rm -rf /var/lib/apt/lists/* && mkdir -p /run/sshd && ssh-keygen -A
CMD ["/usr/sbin/sshd", "-D", "-e"]
