#!/bin/bash

cleanup_preseed() {
  # Cleanup child processes sent to the background using &.
  child_processes="$(jobs -pr)"
  if [ -n "${child_processes}" ]; then
    for p in ${child_processes}; do
      kill -9 "${p}"
    done
  fi

  cleanup
}

test_preseed() {
  # Overwrite the regular trap to cleanup background processes.
  trap cleanup_preseed EXIT HUP INT TERM

  reset_systems 4 3 2
  lookup_gateway=$(lxc network get lxdbr0 ipv4.address)

  ceph_cluster_subnet_prefix="10.2.123"
  ceph_cluster_subnet_iface="enp7s0"

  for n in $(seq 2 5); do
    cluster_ip="${ceph_cluster_subnet_prefix}.${n}/24"
    lxc exec "micro0$((n-1))" -- ip addr add "${cluster_ip}" dev "${ceph_cluster_subnet_iface}"
  done

  ovn_underlay_subnet_prefix="10.3.123"
  ovn_underlay_subnet_iface="enp8s0"

  for n in $(seq 2 5); do
    ovn_underlay_ip="${ovn_underlay_subnet_prefix}.${n}/24"
    lxc exec "micro0$((n-1))" -- sh -c "ip addr add ${ovn_underlay_ip} dev ${ovn_underlay_subnet_iface} && ip link set ${ovn_underlay_subnet_iface} up"
  done

  # Create a MicroCloud with storage directly given by-path on one node, and by filter on other nodes.
  preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro01
  ovn_uplink_interface: enp6s0
  ovn_underlay_ip: 10.3.123.2
- name: micro02
  ovn_underlay_ip: 10.3.123.3
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
        wipe: true
        encrypt: true
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk3
        wipe: true
        encrypt: true
- name: micro03
  ovn_underlay_ip: 10.3.123.4
  ovn_uplink_interface: enp6s0

ovn:
  ipv4_gateway: 10.1.123.1/24
  ipv4_range: 10.1.123.100-10.1.123.254
  ipv6_gateway: fd42:1:1234:1234::1/64
  dns_servers: 10.1.123.1,8.8.8.8,fd42:1:1234:1234::1

ceph:
  internal_network: ${ceph_cluster_subnet_prefix}.0/24
  cephfs: true

storage:
  local:
    - find: device_id == *lxd_disk1
      find_min: 2
      find_max: 2
      wipe: true
  ceph:
    - find: device_id == *lxd_disk2
      find_min: 2
      find_max: 2
      wipe: true
      encrypt: true
    - find: device_id == *lxd_disk3
      find_min: 2
      find_max: 2
      wipe: true
      encrypt: true
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro03 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed"

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro02 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro03 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  for m in micro01 micro03 ; do
    validate_system_lxd ${m} 3 disk1 2 1 enp6s0 10.1.123.1/24 10.1.123.100-10.1.123.254 fd42:1:1234:1234::1/64 10.1.123.1,8.8.8.8,fd42:1:1234:1234::1
    validate_system_microceph ${m} 1 1 "${ceph_cluster_subnet_prefix}.0/24" disk2,disk3 disk2 disk3
    validate_system_microovn ${m}  "${ovn_underlay_subnet_prefix}"
  done

  # Disks on micro02 should have been manually selected.
  validate_system_lxd micro02 3 disk2 2 1 enp6s0 10.1.123.1/24 10.1.123.100-10.1.123.254 fd42:1:1234:1234::1/64
  validate_system_microceph micro02 1 1 "${ceph_cluster_subnet_prefix}.0/24"  disk1,disk3 disk1 disk3
  validate_system_microovn micro02 "${ovn_underlay_subnet_prefix}"

  # Grow the MicroCloud with a new node, with filter-based storage selection.
  preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro04
  ovn_uplink_interface: enp6s0
  ovn_underlay_ip: 10.3.123.5
ceph:
  cephfs: true
storage:
  local:
    - find: device_id == *lxd_disk1
      find_min: 1
      find_max: 1
      wipe: true
  ceph:
    - find: device_id == *lxd_disk2
      find_min: 1
      find_max: 1
      wipe: true
      encrypt: true
EOF
  )"

  lxc exec micro04 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed"

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro04 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  validate_system_lxd micro04 4 disk1 1 1 enp6s0 10.1.123.1/24 10.1.123.100-10.1.123.254 fd42:1:1234:1234::1/64
  validate_system_microceph micro04 1 1 "${ceph_cluster_subnet_prefix}.0/24" disk2 disk2
  validate_system_microovn micro04 "${ovn_underlay_subnet_prefix}"

  reset_systems 3 3 2

  # Create a MicroCloud but don't set up storage or network (Should get a FAN setup).
  preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro01
- name: micro02
- name: micro03
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro03 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed"

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro02 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro03 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  for m in micro01 micro02 micro03 ; do
    validate_system_lxd ${m} 3
    validate_system_microceph ${m}
    validate_system_microovn ${m}
  done

  reset_systems 3 3 2

  # Create a MicroCloud if we don't have MicroOVN or MicroCeph installed.
  lxc exec micro01 -- snap disable microceph
  lxc exec micro01 -- snap disable microovn
  lxc exec micro01 -- snap restart microcloud
  sleep 1

  preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro01
- name: micro02
- name: micro03
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro03 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed"

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro02 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro03 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  for m in micro01 micro02 micro03 ; do
    validate_system_lxd ${m} 3
  done

  reset_systems 4 2 1

  # Create a MicroCloud with MicroCeph only across a subset of the members.
  preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro01
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
        wipe: true
        encrypt: true
- name: micro02
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
        wipe: true
        encrypt: true
- name: micro03
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
        wipe: true
        encrypt: true
- name: micro04
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
      wipe: true

ovn:
  ipv4_gateway: 10.1.123.1/24
  ipv4_range: 10.1.123.100-10.1.123.254
  ipv6_gateway: fd42:1:1234:1234::1/64
  dns_servers: 10.1.123.1,8.8.8.8,fd42:1:1234:1234::1

ceph:
  cephfs: true
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro03 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro04 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed"

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro02 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro03 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro04 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  for m in micro01 micro02 micro03 micro04; do
    validate_system_lxd ${m} 4 disk2 1 1 enp6s0 10.1.123.1/24 10.1.123.100-10.1.123.254 fd42:1:1234:1234::1/64 10.1.123.1,8.8.8.8,fd42:1:1234:1234::1
    validate_system_microovn ${m}

    # micro04 doesn't contribute an OSD to MicroCeph so skip validation of disks.
    if [ "${m}" = "micro04" ]; then
      validate_system_microceph ${m} 1
    else
      validate_system_microceph ${m} 1 1 disk1 disk1
    fi
  done

  reset_systems 2 2 2
  echo "Fail to create a MicroCloud if all systems have defined disks and a filter for Ceph"

  preseed="$(cat << EOF
initiator: micro01
lookup_subnet: 10.0.0.0/8
session_passphrase: abcd
systems:
  - name: micro01
    storage:
      ceph:
        - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
          wipe: true
  - name: micro02
    storage:
      ceph:
        - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
          wipe: true
storage:
  cephfs: true
  ceph:
    - find: device_id == *lxd_disk2
      find_min: 1
      wipe: true
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  ! lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed 2>err > out' <<< "$preseed" || false

  lxc exec micro01 -- cat err | grep -q "Ceph disk filter cannot be used. All systems have explicitly specified disks"

  child_processes="$(jobs -pr)"
  if [ -n "${child_processes}" ]; then
    for p in ${child_processes}; do
      kill -9 "${p}"
    done
  fi

  reset_systems 2 2 2
  echo "Fail to create a MicroCloud if all systems have defined disks and a filter for ZFS"

  preseed="$(cat << EOF
initiator: micro01
lookup_subnet: 10.0.0.0/8
session_passphrase: abcd
systems:
  - name: micro01
    storage:
      local:
        path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
        wipe: true
  - name: micro02
    storage:
      local:
        path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
        wipe: true
storage:
  cephfs: true
  local:
    - find: device_id == *lxd_disk2
      find_min: 1
      wipe: true
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  ! lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed 2>err > out' <<< "$preseed" || false

  lxc exec micro01 -- cat err | grep -q "Local disk filter cannot be used. All systems have explicitly specified a disk"

  child_processes="$(jobs -pr)"
  if [ -n "${child_processes}" ]; then
    for p in ${child_processes}; do
      kill -9 "${p}"
    done
  fi

  # Create a MicroCloud with an IPv6 only uplink.
  reset_systems 3 2 1

  preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro01
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
- name: micro02
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
- name: micro03
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
ovn:
  ipv6_gateway: fd42:1:1234:1234::1/64
  dns_servers: fd42:1:1234:1234::1
ceph:
  cephfs: true
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro03 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed"

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro02 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro03 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  for m in micro01 micro02 micro03 ; do
    # Pass empty strings for the ipv4_gateway and ipv4_ranges as the uplink is IPv6 only.
    validate_system_lxd ${m} 3 disk1 2 1 enp6s0 "" "" fd42:1:1234:1234::1/64 fd42:1:1234:1234::1
    validate_system_microceph ${m} 1 disk2
    validate_system_microovn ${m}
  done

  # Create a MicroCloud in unicast mode.
  reset_systems 3 2 1

  micro01_address="$(lxc ls -f csv | grep micro01 | cut -d',' -f3 | cut -d' ' -f1)"
  micro02_address="$(lxc ls -f csv | grep micro02 | cut -d',' -f3 | cut -d' ' -f1)"
  micro03_address="$(lxc ls -f csv | grep micro03 | cut -d',' -f3 | cut -d' ' -f1)"

  preseed="$(cat << EOF
initiator_address: ${micro01_address}
session_passphrase: foo
systems:
- name: micro01
  address: ${micro01_address}
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
- name: micro02
  address: ${micro02_address}
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
- name: micro03
  address: ${micro03_address}
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
ovn:
  ipv4_gateway: 10.1.123.1/24
  ipv4_range: 10.1.123.100-10.1.123.254
  ipv6_gateway: fd42:1:1234:1234::1/64
  dns_servers: 10.1.123.1,8.8.8.8,fd42:1:1234:1234::1
ceph:
  cephfs: true
EOF
  )"

  # First start the initiator and ensure it has an active session.
  # When the joiners reach out using unicast, they expect an active session.
  # If the initiator isn't ready, its API will return an error telling there is no active session.
  # Ensure LXD is up and running on the initiator so we don't have to wait for it to start when running microcloud preseed.
  lxc exec micro01 -- lxc ls
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  # 5s should be enough until the initiator has started the session.
  sleep 5
  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro03 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &

  # Wait until all the microcloud preseed commands on all the systems have returned.
  wait

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro02 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro03 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  for m in micro01 micro02 micro03 ; do
    validate_system_lxd ${m} 3 disk1 2 1 enp6s0 10.1.123.1/24 10.1.123.100-10.1.123.254 fd42:1:1234:1234::1/64 10.1.123.1,8.8.8.8,fd42:1:1234:1234::1
    validate_system_microceph ${m} 1 disk2
    validate_system_microovn ${m}
  done

  # Grow a MicroCeph cluster with a member that has no MicroCeph and no Ceph internal subnet.
  reset_systems 4 2 2

  ceph_cluster_subnet_prefix="10.2.123"
  ceph_cluster_subnet_iface="enp7s0"

  # Only Ceph-hosting members micro01..micro03 get the dedicated Ceph internal subnet.
  for n in $(seq 2 4); do
    cluster_ip="${ceph_cluster_subnet_prefix}.${n}/24"
    lxc exec "micro0$((n-1))" -- ip addr add "${cluster_ip}" dev "${ceph_cluster_subnet_iface}"
  done

  preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro01
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
        wipe: true
- name: micro02
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
        wipe: true
- name: micro03
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
        wipe: true
ovn:
  ipv4_gateway: 10.1.123.1/24
  ipv4_range: 10.1.123.100-10.1.123.254
  ipv6_gateway: fd42:1:1234:1234::1/64
  dns_servers: 10.1.123.1,8.8.8.8,fd42:1:1234:1234::1
ceph:
  internal_network: ${ceph_cluster_subnet_prefix}.0/24
  cephfs: true
EOF
  )"

  lxc exec micro02 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro03 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "$preseed"
  wait

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro02 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q
  lxc exec micro03 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  # Prepare micro04 without MicroCeph, acting as an LXD Ceph client via /etc/ceph.
  lxc exec micro04 -- snap remove --purge microceph
  lxc exec micro04 -- snap restart microcloud
  sleep 1

  ceph_conf="$(lxc exec micro01 -- grep -vE '^(run dir|bluestore_)' /var/snap/microceph/current/conf/ceph.conf)"
  ceph_keyring="$(lxc exec micro01 -- cat /var/snap/microceph/current/conf/ceph.client.admin.keyring)"
  lxc exec micro04 -- mkdir -p -m 0755 /etc/ceph
  lxc exec micro04 -- sh -c 'cat > /etc/ceph/ceph.conf && chmod 0644 /etc/ceph/ceph.conf' <<< "${ceph_conf}"
  lxc exec micro04 -- sh -c 'cat > /etc/ceph/ceph.client.admin.keyring && chmod 0600 /etc/ceph/ceph.client.admin.keyring' <<< "${ceph_keyring}"

  # Declaring Ceph disks on a non-MicroCeph joiner must fail.
  bad_grow_preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro04
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
      wipe: true
    ceph:
      - path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk2
        wipe: true
EOF
  )"

  lxc exec micro04 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "${bad_grow_preseed}" &
  if lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed 2>err > out' <<< "${bad_grow_preseed}"; then
    echo "ERROR: Expected preseed with Ceph disks on non-MicroCeph peer to fail"
    exit 1
  fi

  lxc exec micro01 -- grep -q 'Cannot configure Ceph disks on "micro04": MicroCeph is not installed' err

  child_processes="$(jobs -pr)"
  if [ -n "${child_processes}" ]; then
    for p in ${child_processes}; do
      kill -9 "${p}" || true
      wait "${p}" 2>/dev/null || true
    done
  fi

  # Clear micro04's abandoned joining session from the rejected preseed above.
  lxc exec micro04 -- snap restart microcloud
  lxc exec micro04 --env TEST_CONSOLE=0 -- microcloud waitready --timeout 60

  # Growing micro04 without Ceph disks or a Ceph internal subnet succeeds.
  grow_preseed="$(cat << EOF
lookup_subnet: ${lookup_gateway}
initiator: micro01
session_passphrase: foo
systems:
- name: micro04
  ovn_uplink_interface: enp6s0
  storage:
    local:
      path: /dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_lxd_disk1
      wipe: true
EOF
  )"

  lxc exec micro04 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "${grow_preseed}" &
  lxc exec micro01 --env TEST_CONSOLE=0 -- sh -c 'microcloud preseed > out' <<< "${grow_preseed}"
  wait

  lxc exec micro01 -- tail -1 out | grep "MicroCloud is ready" -q
  lxc exec micro04 -- tail -2 out | head -1 | grep "Successfully joined the MicroCloud cluster and closing the session" -q

  # Wait for member roles to refresh from the next heartbeat before status/removal checks.
  for _ in $(seq 1 40) ; do
    if lxc exec micro01 --env "TEST_CONSOLE=0" -- microcloud cluster list | grep -q PENDING ; then
      sleep 1
    else
      break
    fi
  done

  lxc exec micro01 -- lxc cluster list --format json | jq -e 'length == 4'
  lxc exec micro01 -- microcloud cluster list --format json | jq -e 'length == 4'
  lxc exec micro01 -- microceph cluster list --format json | jq -e 'length == 3 and (map(.name) | index("micro04") == null)'
  lxc exec micro04 -- lxc query '/1.0/storage-pools/remote?target=micro04' | jq -e '.status == "Created"'
  lxc exec micro04 -- lxc query '/1.0/storage-pools/remote-fs?target=micro04' | jq -e '.status == "Created"'
  lxc exec micro04 -- lxc storage volume create remote non-ceph-vol size=16MiB
  lxc exec micro04 -- lxc storage volume delete remote non-ceph-vol

  # Status must not report micro04 as an error from either a Ceph or non-Ceph member.
  for m in micro01 micro04; do
    status_out="$(lxc exec "${m}" --env "TEST_CONSOLE=0" -- microcloud status)"
    if grep -q "MicroCloud members not found in MicroCeph" <<< "${status_out}"; then
      echo "ERROR: Unexpected MicroCeph orphan error on ${m}:"
      echo "${status_out}"
      exit 1
    fi
  done

  # Removing a Ceph-hosting member from the non-MicroCeph member proxies MicroCeph removal.
  # Force is required because micro03 hosts an OSD, local default volumes, and shrinks MicroCeph below 3 members.
  lxc exec micro04 --env "TEST_CONSOLE=0" -- microcloud remove micro03 --force
  lxc exec micro01 -- lxc cluster list --format json | jq -e 'length == 3 and (map(.server_name) | index("micro03") == null)'
  lxc exec micro01 -- microcloud cluster list --format json | jq -e 'length == 3 and (map(.name) | index("micro03") == null)'
  lxc exec micro01 -- microceph cluster list --format json | jq -e 'length == 2 and (map(.name) | index("micro03") == null)'

  # Removing the non-MicroCeph member cleanly (without --force) from a Ceph-hosting member succeeds once its default local volumes are removed.
  lxc exec micro01 -- lxc config unset storage.images_volume --target micro04
  lxc exec micro01 -- lxc config unset storage.backups_volume --target micro04
  lxc exec micro01 -- lxc storage volume delete local images --target micro04
  lxc exec micro01 -- lxc storage volume delete local backups --target micro04
  lxc exec micro01 --env "TEST_CONSOLE=0" -- microcloud remove micro04
  lxc exec micro01 -- lxc cluster list --format json | jq -e 'length == 2 and (map(.server_name) | index("micro04") == null)'
  lxc exec micro01 -- microcloud cluster list --format json | jq -e 'length == 2 and (map(.name) | index("micro04") == null)'
  lxc exec micro01 -- microceph cluster list --format json | jq -e 'length == 2'
}
