# Pinned by version and multi-arch index digest so the seeded image hash sees a
# base change. Update both together.
FROM jenkins/jenkins:2.568.3-lts@sha256:c1e4c349365f6d16d88595b2c5f7e8ff39b8ae1d061f62420bac193b4b9616d0

LABEL org.opencontainers.image.source="https://github.com/atm1020/JenkTui"

# Switch to jenkins user (already exists in the base image)
USER jenkins

# Add a plugin list and preinstall with the official CLI
COPY plugins.txt /usr/share/jenkins/ref/plugins.txt
RUN jenkins-plugin-cli --latest false --plugin-file /usr/share/jenkins/ref/plugins.txt

# Seed: create user + sample jobs on first boot
COPY init.groovy.d/ /usr/share/jenkins/ref/init.groovy.d/
