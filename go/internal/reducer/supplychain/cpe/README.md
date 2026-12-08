# cpe

Deterministic, anti-collision matching from NVD CPE 2.3 `vulnerability.affected_product`
criteria to:

1. Owned Maven/Gradle/sbt dependencies (`groupId:artifactId`) declared in source manifests.
2. Owned EC2 managed-node applications reported via `aws_ssm_host_application`.

## Matching & Confidence Tiers

- `cpe_exact`: Exact curated GAV-to-CPE mapping (e.g., `org.apache.struts:struts2-core`
  -> `apache:struts`, `org.jboss.seam:jboss-seam` -> `redhat:jboss_seam`,
  `org.apache.shindig:*` -> `apache:shindig`, `org.apache.tomcat:*` -> `apache:tomcat`,
  `org.apache.logging.log4j:log4j-core` -> `apache:log4j`,
  `org.springframework:spring-*` -> `pivotal_software:spring_framework` /
  `vmware:spring_framework`) or unambiguous reverse-DNS `groupId` -> `vendor` +
  `artifactId` -> `product` match with CPE version/range evaluation.
- `cpe_mapped`: Deterministic curated alias or host package mapping (e.g.,
  `apache-tomcat` / `tomcat9` -> `apache:tomcat`, `java-11-amazon-corretto` ->
  `amazon:corretto`, legacy `struts:struts` or `log4j:log4j`).

## Anti-Collision Rules

- Vendor contradictions between `groupId` / host package vendor and CPE `vendor`
  are rejected (e.g., `com.other:struts-utils` never matches `apache:struts`).
- Bare generic artifact names (`core`, `server`, `api`, `common`, `client`,
  `utils`) never match outside curated explicit `(groupId, artifactId)` entries.
- Non-application CPE parts (e.g., OS `o`, hardware `h`) and non-JVM `target_sw`
  constraints are rejected for Maven coordinates.
