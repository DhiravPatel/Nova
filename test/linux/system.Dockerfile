# A plain system with systemd as its first program, for container.sh.
ARG FROM
FROM ${FROM}
RUN if command -v apt-get >/dev/null; then \
      apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq systemd systemd-sysv dbus gpg curl python3 procps iproute2 apt-utils passwd; \
    else \
      dnf install -y -q systemd dbus gnupg2-full --allowerasing && dnf install -y -q python3 procps-ng iproute createrepo_c rpm-sign shadow-utils util-linux findutils diffutils tar --allowerasing; \
    fi
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
