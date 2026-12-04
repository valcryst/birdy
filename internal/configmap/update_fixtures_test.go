package configmap_test

// The fixtures of the updater tests. Each pair is one config before a draft and the
// exact bytes the draft must write, so a test that compares them also holds every
// byte the draft must leave alone.

const verizonPeerEntry = `define OWNAS = 197269;

include "bgp.d/verizon.conf";
`

const verizonPeerConfig = `filter upstream_import {
  accept;
}

filter upstream_export {
  reject;
}

template bgp verizon {
  local as OWNAS;
  multihop 2;
  passive;
  ipv4 {
    table T_VERIZON;
    import filter upstream_import;
    next hop self;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
  ipv4 { import keep filtered on; }; # lab override
}
`

const verizonPeerChanged = `filter upstream_import {
  accept;
}

filter upstream_export {
  reject;
}

template bgp verizon {
  local as OWNAS;
  multihop 2;
  passive;
  ipv4 {
    table T_VERIZON;
    import filter upstream_import;
    next hop self;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.4 as 7020;
  ipv4 { import keep filtered on; }; # lab override
}
`

const channelConfig = `template bgp versatel {
  local as OWNAS;
  ipv4 {
    import filter upstream_import;
    next hop self;
  };
}

filter upstream_import {
  accept;
}

filter upstream_export {
  reject;
}

protocol bgp AS8881_SR3_V4 from versatel {
  source address 10.77.1.1;
  neighbor 10.77.1.2 as 8881;
  ipv4 { import keep filtered on; };
}

protocol bgp AS8881_SR3_V6 from versatel {
  source address 2001:db8:11::1;
  neighbor 2001:db8:11::2 as 8881;
}
`

const channelConfigChanged = `template bgp versatel {
  local as OWNAS;
  ipv4 {
    import filter upstream_import;
    next hop self;
  };
}

filter upstream_import {
  accept;
}

filter upstream_export {
  reject;
}

protocol bgp AS8881_SR3_V4 from versatel {
  source address 10.77.1.1;
  neighbor 10.77.1.2 as 8881;
  ipv4 { import keep filtered on; export filter upstream_export; };
}

protocol bgp AS8881_SR3_V6 from versatel {
  source address 2001:db8:11::1;
  neighbor 2001:db8:11::2 as 8881;
  ipv6 {
    import none;
  };
}
`

const ritterTemplateConfig = `template bgp ritter {
  local as OWNAS;
  ipv4 {
    import all;
    export all;
    next hop self;
  };
}
`

const ritterTemplateChanged = `template bgp ritter {
  local as OWNAS;
  ipv4 {
    import all;
    export all;
    next hop self;
  };
}

protocol bgp iBGP_NEW from ritter {
  neighbor 10.99.0.9 as 197269;
  source address 10.99.0.8;
  ipv4 {
    import none;
  };
}
`

const entryConfig = `include "bgp.d/ritter.conf";
include "bgp.d/old.conf";
`

const entryConfigChanged = `include "bgp.d/ritter.conf";
include "bgp.d/old.conf";

protocol bgp STANDALONE_V4 {
  neighbor 10.99.10.10 as 197269;
  password "router-secret";
}
`

const oldPeerConfig = `protocol bgp iBGP_OLD from ritter {
  source address 10.99.0.1;
  neighbor 10.99.0.2 as 197269;
}
`

const defineConfig = `define CUSTOMER_NETS = [ 192.0.2.0/24, 198.51.100.0/24 ];

define BLACKHOLE = (65535, 666);

define ORPHAN_TAG = (65535, 999);

protocol static AS197269_PI4 {
  ipv4;
  route 198.51.100.0/24 blackhole;
  route 198.51.100.0/25 blackhole;
}
`

const passwordPeerConfig = `protocol bgp AS702_SR3_V4 {
  neighbor 10.77.3.3 as 702;
  authentication md5;
  password "old-secret";
}
`

const passwordPeerChanged = `protocol bgp AS702_SR3_V4 {
  neighbor 10.77.3.3 as 702;
  authentication md5;
  password "new-secret";
}
`

const defineConfigChanged = `define CUSTOMER_AS = [ 64500, 64501..64510 ];
define CUSTOMER_NETS = [ 203.0.113.0/24, 198.51.100.0/24{24,25} ];

define BLACKHOLE = (65535, 777);

protocol static AS197269_PI4 {
  ipv4;
  route 198.51.100.0/24 prohibit;
  route 198.51.100.0/25 blackhole;
  route 203.0.113.0/24 via 10.77.3.2;
}
`

const serverConfig = `roa4 table r4;

protocol rpki {
  roa4 { table r4; };
  remote 10.99.0.30 port 3323;
  retry keep 90;
  refresh keep 900;
  expire keep 172800;
}

protocol bmp {
  station address ip 192.0.2.20 port 1790;
  monitoring rib in pre_policy;
  tx buffer limit 64;
}
`

const serverConfigChanged = `roa4 table r4;

protocol rpki {
  roa4 { table r4; };
  remote 10.99.0.31 port 3324;
  retry keep 120;
  refresh keep 900;
  expire keep 172800;
}

protocol bmp {
  station address ip 192.0.2.21 port 1791;
  monitoring rib in pre_policy;
  tx buffer limit 128;
}
`

const routerConfig = `# Lab: stderr statt syslog
log stderr all;

router id 10.99.0.1;

protocol device {
  scan time 10;
}
`

const routerConfigChanged = `# Lab: stderr statt syslog
log stderr all;

router id 10.99.0.9;

protocol device {
  scan time 10;
}
`
