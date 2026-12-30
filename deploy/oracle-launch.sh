#!/bin/bash
# Run in OCI Cloud Shell. Creates the free forum server (VM.Standard.A1.Flex,
# 1 OCPU, 6 GB, Ubuntu 24.04) and retries every zone about every two minutes until one
# has room. Output goes to ~/launch.log.
T=$OCI_TENANCY
KEY=${FORUM_SSH_KEY:-'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICEh9NCq2ArBuMdlV7NhoQAn5o+TV1PSCGi2iBY0MSZz oracle-forum'}
echo "$KEY" > ~/forum.pub
if oci compute instance list -c "$T" --query 'data[?"display-name"==`forum` && "lifecycle-state"!=`TERMINATED`].id' --raw-output | grep -q ocid; then echo "forum already exists"; exit 0; fi
SUBNET=$(oci network subnet list -c "$T" --query 'data[?"prohibit-public-ip-on-vnic"==`false`]|[0].id' --raw-output)
if [ -z "$SUBNET" ] || [ "$SUBNET" = "None" ]; then
  VCN=$(oci network vcn create -c "$T" --cidr-blocks '["10.0.0.0/16"]' --display-name forum-vcn --dns-label forumvcn --query data.id --raw-output --wait-for-state AVAILABLE)
  IGW=$(oci network internet-gateway create -c "$T" --vcn-id "$VCN" --is-enabled true --display-name forum-igw --query data.id --raw-output --wait-for-state AVAILABLE)
  RT=$(oci network vcn get --vcn-id "$VCN" --query 'data."default-route-table-id"' --raw-output)
  oci network route-table update --rt-id "$RT" --route-rules "[{\"destination\":\"0.0.0.0/0\",\"networkEntityId\":\"$IGW\"}]" --force >/dev/null
  SL=$(oci network vcn get --vcn-id "$VCN" --query 'data."default-security-list-id"' --raw-output)
  oci network security-list update --security-list-id "$SL" --force --ingress-security-rules '[{"protocol":"6","source":"0.0.0.0/0","tcpOptions":{"destinationPortRange":{"min":22,"max":22}}},{"protocol":"6","source":"0.0.0.0/0","tcpOptions":{"destinationPortRange":{"min":80,"max":80}}},{"protocol":"6","source":"0.0.0.0/0","tcpOptions":{"destinationPortRange":{"min":443,"max":443}}}]' >/dev/null
  SUBNET=$(oci network subnet create -c "$T" --vcn-id "$VCN" --cidr-block 10.0.0.0/24 --display-name forum-subnet --dns-label pub --query data.id --raw-output --wait-for-state AVAILABLE)
fi
IMG=$(oci compute image list -c "$T" --operating-system "Canonical Ubuntu" --operating-system-version "24.04" --shape VM.Standard.A1.Flex --sort-by TIMECREATED --sort-order DESC --limit 1 --query 'data[0].id' --raw-output)
ADS=$(oci iam availability-domain list -c "$T" --query 'data[].name' --raw-output | tr -d '[],"')
echo "subnet=$SUBNET"
echo "image=$IMG"
echo "zones=$(echo $ADS)"
n=0
while true; do
  n=$((n+1))
  for AD in $ADS; do
    OUT=$(oci compute instance launch -c "$T" --availability-domain "$AD" --shape VM.Standard.A1.Flex --shape-config '{"ocpus":1,"memoryInGBs":6}' --image-id "$IMG" --subnet-id "$SUBNET" --assign-public-ip true --display-name forum --ssh-authorized-keys-file ~/forum.pub --no-retry 2>&1)
    if echo "$OUT" | grep -q '"lifecycle-state"'; then echo "$(date -u +%T) CREATED in $AD"; echo "$OUT" | grep -m1 '"id"'; exit 0; fi
    MSG=$(echo "$OUT" | grep -o '"message": "[^"]*"' | head -1)
    echo "$(date -u +%T) try $n ${AD##*:}: $MSG"
    # Oracle limits how often a free account may ask; back off when it says so.
    if echo "$MSG" | grep -q "Too many requests"; then sleep 120; else sleep 20; fi
  done
  sleep 40
done
