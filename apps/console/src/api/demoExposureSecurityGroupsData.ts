// api/demoExposureSecurityGroupsData.ts
// Synthetic AWS EC2 Security Group fixtures for demo mode (#12795).
// All account IDs, ARNs, and ENI IDs are fictional.

export interface DemoSecurityGroupRuleWire {
  readonly direction: string;
  readonly endpoint: string;
  readonly endpoint_type: string;
  readonly from_port?: number;
  readonly ip_protocol: string;
  readonly is_internet: boolean;
  readonly rule_uid: string;
  readonly source_kind: string;
  readonly to_port?: number;
}

export interface DemoSecurityGroupAttachmentWire {
  readonly eni_id: string;
  readonly eni_uid: string;
  readonly resource_id?: string;
  readonly resource_name?: string;
  readonly resource_type?: string;
  readonly resource_uid?: string;
}

export interface DemoSecurityGroupWire {
  readonly account_id: string;
  readonly account_name: string;
  readonly arn: string;
  readonly attached_eni_count: number;
  readonly attachments: readonly DemoSecurityGroupAttachmentWire[];
  readonly egress_rule_count: number;
  readonly egress_rules: readonly DemoSecurityGroupRuleWire[];
  readonly ingress_rule_count: number;
  readonly ingress_rules: readonly DemoSecurityGroupRuleWire[];
  readonly internet_egress_count: number;
  readonly internet_ingress_count: number;
  readonly name: string;
  readonly region: string;
  readonly resource_id: string;
  readonly risk_flags: readonly string[];
  readonly uid: string;
}

export const DEMO_SECURITY_GROUPS: readonly DemoSecurityGroupWire[] = [
  {
    account_id: "111122223333",
    account_name: "prod-us",
    arn: "arn:aws:ec2:us-east-1:111122223333:security-group/sg-0a1b2c3d4e5f0001",
    attached_eni_count: 3,
    attachments: [
      {
        eni_id: "eni-01010101",
        eni_uid: "aws:ec2:network-interface:us-east-1:111122223333:eni-01010101",
        resource_id: "i-0a1b2c3d4e5f0001",
        resource_name: "checkout-bastion-1",
        resource_type: "aws_ec2_instance",
        resource_uid: "aws:ec2:instance:us-east-1:111122223333:i-0a1b2c3d4e5f0001",
      },
    ],
    egress_rule_count: 1,
    egress_rules: [
      {
        direction: "egress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        ip_protocol: "-1",
        is_internet: true,
        rule_uid: "sgr-egress-0001",
        source_kind: "aws_ec2_security_group_rule",
      },
    ],
    ingress_rule_count: 3,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 22,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0001-ssh",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 22,
      },
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 5432,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0001-pg",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 5432,
      },
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 443,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0001-https",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 443,
      },
    ],
    internet_egress_count: 1,
    internet_ingress_count: 3,
    name: "prod-checkout-legacy-sg",
    region: "us-east-1",
    resource_id: "sg-0a1b2c3d4e5f0001",
    risk_flags: ["db_ports", "public_all_egress", "public_non_web", "ssh"],
    uid: "aws:ec2:security-group:us-east-1:111122223333:sg-0a1b2c3d4e5f0001",
  },
  {
    account_id: "111122223333",
    account_name: "prod-us",
    arn: "arn:aws:ec2:us-east-1:111122223333:security-group/sg-0a1b2c3d4e5f0002",
    attached_eni_count: 2,
    attachments: [
      {
        eni_id: "eni-02020202",
        eni_uid: "aws:ec2:network-interface:us-east-1:111122223333:eni-02020202",
        resource_id: "alb-checkout-prod",
        resource_name: "checkout-prod-alb",
        resource_type: "aws_elbv2_load_balancer",
        resource_uid: "aws:elbv2:load-balancer:us-east-1:111122223333:alb-checkout-prod",
      },
    ],
    egress_rule_count: 1,
    egress_rules: [
      {
        direction: "egress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        ip_protocol: "-1",
        is_internet: true,
        rule_uid: "sgr-egress-0002",
        source_kind: "aws_ec2_security_group_rule",
      },
    ],
    ingress_rule_count: 2,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 8443,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0002-alt",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 8443,
      },
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 443,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0002-https",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 443,
      },
    ],
    internet_egress_count: 1,
    internet_ingress_count: 2,
    name: "prod-edge-origin-sg",
    region: "us-east-1",
    resource_id: "sg-0a1b2c3d4e5f0002",
    risk_flags: ["public_all_egress", "public_non_web"],
    uid: "aws:ec2:security-group:us-east-1:111122223333:sg-0a1b2c3d4e5f0002",
  },
  {
    account_id: "444455556666",
    account_name: "staging-us",
    arn: "arn:aws:ec2:us-west-2:444455556666:security-group/sg-0a1b2c3d4e5f0003",
    attached_eni_count: 1,
    attachments: [
      {
        eni_id: "eni-03030303",
        eni_uid: "aws:ec2:network-interface:us-west-2:444455556666:eni-03030303",
        resource_id: "i-0a1b2c3d4e5f0002",
        resource_name: "staging-worker-2",
        resource_type: "aws_ec2_instance",
        resource_uid: "aws:ec2:instance:us-west-2:444455556666:i-0a1b2c3d4e5f0002",
      },
    ],
    egress_rule_count: 1,
    egress_rules: [
      {
        direction: "egress",
        endpoint: "10.20.0.0/16",
        endpoint_type: "cidr_block",
        from_port: 443,
        ip_protocol: "tcp",
        is_internet: false,
        rule_uid: "sgr-egress-0003",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 443,
      },
    ],
    ingress_rule_count: 1,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 22,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0003-ssh",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 22,
      },
    ],
    internet_egress_count: 0,
    internet_ingress_count: 1,
    name: "staging-admin-ssh-sg",
    region: "us-west-2",
    resource_id: "sg-0a1b2c3d4e5f0003",
    risk_flags: ["public_non_web", "ssh"],
    uid: "aws:ec2:security-group:us-west-2:444455556666:sg-0a1b2c3d4e5f0003",
  },
  {
    account_id: "444455556666",
    account_name: "staging-us",
    arn: "arn:aws:ec2:us-west-2:444455556666:security-group/sg-0a1b2c3d4e5f0004",
    attached_eni_count: 0,
    attachments: [],
    egress_rule_count: 0,
    egress_rules: [],
    ingress_rule_count: 1,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "10.20.0.0/16",
        endpoint_type: "cidr_block",
        from_port: 5432,
        ip_protocol: "tcp",
        is_internet: false,
        rule_uid: "sgr-in-0004-int",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 5432,
      },
    ],
    internet_egress_count: 0,
    internet_ingress_count: 0,
    name: "staging-orphaned-db-sg",
    region: "us-west-2",
    resource_id: "sg-0a1b2c3d4e5f0004",
    risk_flags: ["unused"],
    uid: "aws:ec2:security-group:us-west-2:444455556666:sg-0a1b2c3d4e5f0004",
  },
  {
    account_id: "111122223333",
    account_name: "prod-us",
    arn: "arn:aws:ec2:us-east-1:111122223333:security-group/sg-0a1b2c3d4e5f0005",
    attached_eni_count: 4,
    attachments: [
      {
        eni_id: "eni-05050505",
        eni_uid: "aws:ec2:network-interface:us-east-1:111122223333:eni-05050505",
        resource_id: "eks-payments-node-1",
        resource_name: "eks-payments-node-1",
        resource_type: "aws_ec2_instance",
        resource_uid: "aws:ec2:instance:us-east-1:111122223333:eks-payments-node-1",
      },
    ],
    egress_rule_count: 1,
    egress_rules: [
      {
        direction: "egress",
        endpoint: "10.10.0.0/16",
        endpoint_type: "cidr_block",
        from_port: 443,
        ip_protocol: "tcp",
        is_internet: false,
        rule_uid: "sgr-egress-0005",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 443,
      },
    ],
    ingress_rule_count: 1,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "pl-0123456789abcdef0",
        endpoint_type: "prefix_list",
        from_port: 443,
        ip_protocol: "tcp",
        is_internet: false,
        rule_uid: "sgr-in-0005-cf",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 443,
      },
    ],
    internet_egress_count: 0,
    internet_ingress_count: 0,
    name: "prod-payments-cf-only-sg",
    region: "us-east-1",
    resource_id: "sg-0a1b2c3d4e5f0005",
    risk_flags: [],
    uid: "aws:ec2:security-group:us-east-1:111122223333:sg-0a1b2c3d4e5f0005",
  },
];
