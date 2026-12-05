#!/usr/bin/with-contenv bash
# The image turns TCP forwarding off; a jump host needs it (direct-tcpip).
# sshd takes the first value it reads, so a line at the top wins.
sed -i '1i AllowTcpForwarding yes' /config/sshd/sshd_config
# OpenSSH 9.8+ penalises a source address for connections that never log in (ssh-keyscan,
# the readiness waits) and for failed logins (TestAuthRejected), then drops it: tazsh sees EOF.
# Every test connects from the same address, so the test containers turn penalties off.
sed -i '1i PerSourcePenalties no' /config/sshd/sshd_config
