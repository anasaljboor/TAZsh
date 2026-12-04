#!/usr/bin/with-contenv bash
# The image turns TCP forwarding off; a jump host needs it (direct-tcpip).
# sshd takes the first value it reads, so a line at the top wins.
sed -i '1i AllowTcpForwarding yes' /config/sshd/sshd_config
