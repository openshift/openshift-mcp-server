package fencing

import (
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/stretchr/testify/suite"
)

type STONITHHandlerSuite struct {
	suite.Suite
}

func (s *STONITHHandlerSuite) TestInvalidNodeType() {
	params := api.ToolHandlerParams{
		Request: staticRequest{args: map[string]any{
			"node": 12345,
		}},
	}
	result, err := checkSTONITHStatus(params)
	s.Require().NoError(err)
	s.Require().NotNil(result.Error)
	s.Contains(result.Error.Error(), "failed to check STONITH status")
}

func (s *STONITHHandlerSuite) TestInvalidTimeoutType() {
	params := api.ToolHandlerParams{
		Request: staticRequest{args: map[string]any{
			"timeout_seconds": "not-a-number",
		}},
	}
	result, err := checkSTONITHStatus(params)
	s.Require().NoError(err)
	s.Require().NotNil(result.Error)
	s.Contains(result.Error.Error(), "timeout_seconds must be a numeric value")
}

func (s *STONITHHandlerSuite) TestInvalidTimeoutValue() {
	params := api.ToolHandlerParams{
		Request: staticRequest{args: map[string]any{
			"timeout_seconds": float64(0),
		}},
	}
	result, err := checkSTONITHStatus(params)
	s.Require().NoError(err)
	s.Require().NotNil(result.Error)
	s.Contains(result.Error.Error(), "timeout_seconds must be an integer >= 1")
}

func (s *STONITHHandlerSuite) TestParseSectionsBasic() {
	raw := `===PCS_STATUS===
Cluster name: ostest
Online: [ master-0 master-1 ]
===PCS_STONITH_CONFIG===
 Resource: fence_master_0 (class=stonith type=fence_ipmilan)
  Attributes: fence_master_0-instance_attributes
              ipaddr=192.168.1.10
              lanplus=1
===PCS_STONITH_STATUS===
  * fence_master_0	(stonith:fence_ipmilan):	 Started master-1
===PCS_STONITH_HISTORY===
No fencing actions recorded.
===PCS_QUORUM_STATUS===
Quorate:          Yes
Expected votes:   2
===PCS_PROPERTY===
stonith-enabled: true
no-quorum-policy: stop
===END===`

	sections := parseSections(raw)
	s.Contains(sections["PCS_STATUS"], "Cluster name: ostest")
	s.Contains(sections["PCS_STONITH_CONFIG"], "fence_master_0")
	s.Contains(sections["PCS_STONITH_STATUS"], "Started master-1")
	s.Contains(sections["PCS_QUORUM_STATUS"], "Quorate")
	s.Contains(sections["PCS_PROPERTY"], "stonith-enabled: true")
}

func (s *STONITHHandlerSuite) TestBuildReportHealthy() {
	raw := `===PCS_STATUS===
Cluster name: ostest
Online: [ master-0 master-1 ]
OFFLINE: [ ]
===PCS_STONITH_CONFIG===
 Resource: fence_master_0 (class=stonith type=fence_ipmilan)
===PCS_STONITH_STATUS===
  * fence_master_0	(stonith:fence_ipmilan):	 Started master-1
  * fence_master_1	(stonith:fence_ipmilan):	 Started master-0
===PCS_STONITH_HISTORY===
No fencing actions recorded.
===PCS_QUORUM_STATUS===
Quorate:          Yes
Expected votes:   2
===PCS_PROPERTY===
stonith-enabled: true
no-quorum-policy: stop
===END===`

	report, issues := buildSTONITHReport("master-0", raw)
	s.Contains(report, "TNF STONITH Status")
	s.Contains(report, "master-0, master-1")
	s.Contains(report, "fence_master_0")
	s.Contains(report, "Quorate")
	s.Empty(issues)
}

func (s *STONITHHandlerSuite) TestBuildReportStonithDisabled() {
	raw := `===PCS_STATUS===
Cluster name: ostest
Online: [ master-0 master-1 ]
===PCS_STONITH_CONFIG===
 Resource: fence_master_0 (class=stonith type=fence_ipmilan)
===PCS_STONITH_STATUS===
  * fence_master_0	(stonith:fence_ipmilan):	 Started master-1
===PCS_STONITH_HISTORY===
===PCS_QUORUM_STATUS===
Quorate:          Yes
===PCS_PROPERTY===
stonith-enabled: false
no-quorum-policy: stop
===END===`

	_, issues := buildSTONITHReport("master-0", raw)
	s.Contains(issues, "STONITH is disabled (stonith-enabled: false)")
}

func (s *STONITHHandlerSuite) TestBuildReportNodeOffline() {
	raw := `===PCS_STATUS===
Cluster name: ostest
Online: [ master-0 ]
OFFLINE: [ master-1 ]
===PCS_STONITH_CONFIG===
 Resource: fence_master_0 (class=stonith type=fence_ipmilan)
===PCS_STONITH_STATUS===
  * fence_master_0	(stonith:fence_ipmilan):	 Stopped
===PCS_STONITH_HISTORY===
===PCS_QUORUM_STATUS===
Quorate:          No
===PCS_PROPERTY===
stonith-enabled: true
===END===`

	_, issues := buildSTONITHReport("master-0", raw)
	s.Contains(issues, "nodes offline: master-1")
	s.Contains(issues, "STONITH device stopped: * fence_master_0\t(stonith:fence_ipmilan):\t Stopped")
	s.Contains(issues, "cluster is NOT quorate")
}

func (s *STONITHHandlerSuite) TestBuildReportNoDevices() {
	raw := `===PCS_STATUS===
Cluster name: ostest
Online: [ master-0 master-1 ]
===PCS_STONITH_CONFIG===
NO stonith devices configured
===PCS_STONITH_STATUS===
===PCS_STONITH_HISTORY===
===PCS_QUORUM_STATUS===
Quorate:          Yes
===PCS_PROPERTY===
stonith-enabled: true
===END===`

	_, issues := buildSTONITHReport("master-0", raw)
	s.Contains(issues, "no STONITH devices configured")
}

func (s *STONITHHandlerSuite) TestExtractBracketedList() {
	nodes := extractBracketedList("Online: [ master-0 master-1 ]")
	s.Equal([]string{"master-0", "master-1"}, nodes)

	empty := extractBracketedList("OFFLINE: [ ]")
	s.Nil(empty)

	none := extractBracketedList("no brackets here")
	s.Nil(none)
}

func (s *STONITHHandlerSuite) TestRedactCredentials() {
	raw := ` Resource: fence_master_0 (class=stonith type=fence_ipmilan)
  Attributes: fence_master_0-instance_attributes
              ipaddr=192.168.1.10
              username=admin
              password=hunter2
              passwd='s3cr3t'
              pcmk_host_passwd="quoted-secret"
              ipmi_username=root
              authkey=abc123
              lanplus=1
              method=onoff`

	redacted := redactCredentials(raw)

	s.Contains(redacted, "ipaddr=192.168.1.10", "non-credential params must stay visible")
	s.Contains(redacted, "lanplus=1")
	s.Contains(redacted, "method=onoff")
	s.NotContains(redacted, "hunter2")
	s.NotContains(redacted, "s3cr3t")
	s.NotContains(redacted, "quoted-secret")
	s.NotContains(redacted, "abc123")
	s.Contains(redacted, "password=***REDACTED***")
	s.Contains(redacted, "passwd=***REDACTED***")
	s.Contains(redacted, "username=***REDACTED***")
	s.Contains(redacted, "pcmk_host_passwd=***REDACTED***")
}

func (s *STONITHHandlerSuite) TestRedactCredentialsNoCredentials() {
	raw := "Online: [ master-0 master-1 ]\nQuorate: Yes\n"
	s.Equal(raw, redactCredentials(raw))
}

// TestRedactCredentialsPCSFormats uses output formats taken from the upstream
// pcs test suite (ClusterLabs/pcs pcs_test) so the patterns match what real
// pcs versions emit.
func (s *STONITHHandlerSuite) TestRedactCredentialsPCSFormats() {
	// Legacy pcs (<= 0.10, RHEL 7/8): plaintext credentials in stonith config.
	// From pcs_test/tier1/legacy/test_stonith.py "stonith config S".
	legacy := ` Resource: S (class=stonith type=fence_pcsmock_params)
  Attributes: S-instance_attributes
    ip=i
    login=l
    password=1234
  Operations:
    monitor: S-monitor-interval-60s
      interval=60s`

	redacted := redactCredentials(legacy)
	s.Contains(redacted, "ip=i", "non-credential params must stay visible")
	s.Contains(redacted, "login=***REDACTED***")
	s.Contains(redacted, "password=***REDACTED***")
	s.NotContains(redacted, "1234")
	s.NotContains(redacted, "login=l\n")

	// Modern pcs (0.11+, RHEL 9+): secret values already hidden by pcs itself;
	// "Secret Attributes:" lists key names only. Redaction must be a no-op here
	// and must not mangle the block.
	// From pcs_test/tier1/stonith/test_config.py.
	modern := ` Resource: S3 (class=stonith type=fence_pcsmock_minimal)
  Attributes: S3-instance_attributes
    ip=hostname.host
    Secret Attributes:
      password
      username
  Operations:
    monitor: S3-monitor-interval-60s
      interval=60s`

	s.Equal(modern, redactCredentials(modern))
}

func TestSTONITHHandler(t *testing.T) {
	suite.Run(t, new(STONITHHandlerSuite))
}
