# Cache times, the owner's rule for every domain: a record at a zone's apex,
# the zone's own NS included, lives 900 seconds; a record on a subdomain lives
# 60; and the SOA lives 60, since a resolver remembers "no such name" for the
# lower of the SOA's TTL and its last field. Route 53 makes each zone's NS and
# SOA records itself, so each is held here with allow_overwrite only to set its
# TTL; the values repeat what Route 53 wrote.

# The root hosted zone. Delegated at the registrar from the management account,
# which is out of scope here. It holds no records of its own: the apex A
# record and every space's records are written by devctl.
resource "aws_route53_zone" "root" {
  name    = var.domain
  comment = "${var.domain} root; delegated at the registrar from the mgmt account"

  lifecycle {
    prevent_destroy = true
  }
}

moved {
  from = aws_route53_zone.env
  to   = aws_route53_zone.root
}

# The hosts zone. accounts on the hosts-operator space writes the A records of
# each <account>.<hosts domain> and each <host>.<hosts domain> and nothing
# else; every other record here is Terraform's. Registered in the mgmt
# account, which points the registration's name servers at this zone
# (hosts_zone_name_servers).
resource "aws_route53_zone" "hosts" {
  name    = local.hosts_domain
  comment = "${local.hosts_domain} SSH hosts; delegated at the registrar from the mgmt account"

  lifecycle {
    prevent_destroy = true
  }
}

# The records that moved with the zone from the mgmt account, at the TTLs the
# top of this file sets. The apex and the two site names point at the `us`
# space's Elastic IP, which devctl owns and the space keeps for life; a
# literal, as in mgmt, since Terraform here never reads a space. accounts refuses any name that already
# has a record, so these names stay out of its reach.
locals {
  us_eip = "16.59.50.66"
}

resource "aws_route53_record" "hosts_apex_a" {
  zone_id = aws_route53_zone.hosts.zone_id
  name    = local.hosts_domain
  type    = "A"
  ttl     = 900
  records = [local.us_eip]
}

resource "aws_route53_record" "hosts_apex_mx" {
  zone_id = aws_route53_zone.hosts.zone_id
  name    = local.hosts_domain
  type    = "MX"
  ttl     = 900
  records = ["1 SMTP.GOOGLE.COM"]
}

resource "aws_route53_record" "hosts_apex_txt" {
  zone_id = aws_route53_zone.hosts.zone_id
  name    = local.hosts_domain
  type    = "TXT"
  ttl     = 900
  records = ["google-site-verification=SVxnpxWDWCdHfyExry-8qSdWZBuM1FUIJMsoRUjXrWQ"]
}

# Site names served by `sites` on `us`, until they are retired separately.
resource "aws_route53_record" "hosts_site" {
  for_each = toset(["dnd", "eastmark"])

  zone_id = aws_route53_zone.hosts.zone_id
  name    = "${each.key}.${local.hosts_domain}"
  type    = "A"
  ttl     = 60
  records = [local.us_eip]
}

# The hosts zone's SOA, which Route 53 made with the zone, held here only to
# set its TTL. A resolver remembers "no such name" for the lower of this TTL
# and the record's last field, so at Route 53's default of 900 a name looked up
# a moment before accounts writes its record is refused for fifteen minutes.
# The value repeats what Route 53 wrote; only the TTL differs.
resource "aws_route53_record" "hosts_soa" {
  zone_id         = aws_route53_zone.hosts.zone_id
  name            = local.hosts_domain
  type            = "SOA"
  ttl             = 60
  allow_overwrite = true
  records         = ["${aws_route53_zone.hosts.primary_name_server}. awsdns-hostmaster.amazon.com. 1 7200 900 1209600 86400"]
}

# The boxes zone. team-box writes each test box's record here; Terraform holds
# only the zone, the apex record that moved with it from the mgmt account and
# the SOA. Registered in the mgmt account, which points the registration's name
# servers at this zone (boxes_zone_name_servers).
resource "aws_route53_zone" "boxes" {
  name    = local.boxes_domain
  comment = "${local.boxes_domain} test boxes; delegated at the registrar from the mgmt account"

  lifecycle {
    prevent_destroy = true
  }
}

# The apex, moved from mgmt: the parked page on the `us` space.
resource "aws_route53_record" "boxes_apex_a" {
  zone_id = aws_route53_zone.boxes.zone_id
  name    = local.boxes_domain
  type    = "A"
  ttl     = 900
  records = [local.us_eip]
}

# The SOA, held only to set its TTL to 60, for the reason the hosts zone's is:
# a box's name looked up just before team-box writes it is refused for no
# longer than a minute.
resource "aws_route53_record" "boxes_soa" {
  zone_id         = aws_route53_zone.boxes.zone_id
  name            = local.boxes_domain
  type            = "SOA"
  ttl             = 60
  allow_overwrite = true
  records         = ["${aws_route53_zone.boxes.primary_name_server}. awsdns-hostmaster.amazon.com. 1 7200 900 1209600 86400"]
}

# Each zone's NS and the root zone's SOA, held only to set their TTLs (see the
# top of this file). The hosts and boxes zones' SOA records are above.
resource "aws_route53_record" "root_ns" {
  zone_id         = aws_route53_zone.root.zone_id
  name            = var.domain
  type            = "NS"
  ttl             = 900
  allow_overwrite = true
  records         = aws_route53_zone.root.name_servers
}

resource "aws_route53_record" "root_soa" {
  zone_id         = aws_route53_zone.root.zone_id
  name            = var.domain
  type            = "SOA"
  ttl             = 60
  allow_overwrite = true
  records         = ["${aws_route53_zone.root.primary_name_server}. awsdns-hostmaster.amazon.com. 1 7200 900 1209600 86400"]
}

resource "aws_route53_record" "hosts_ns" {
  zone_id         = aws_route53_zone.hosts.zone_id
  name            = local.hosts_domain
  type            = "NS"
  ttl             = 900
  allow_overwrite = true
  records         = aws_route53_zone.hosts.name_servers
}

resource "aws_route53_record" "boxes_ns" {
  zone_id         = aws_route53_zone.boxes.zone_id
  name            = local.boxes_domain
  type            = "NS"
  ttl             = 900
  allow_overwrite = true
  records         = aws_route53_zone.boxes.name_servers
}
