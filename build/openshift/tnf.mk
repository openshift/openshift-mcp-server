##@ OpenShift/TNF Evals

# TNF (Two-Node Fencing) eval fixtures.
#
# Scope: these fixtures make the `check-fencing-config` task runnable on any
# OpenShift cluster (including CI-provisioned and VM clusters) by installing a
# minimal BareMetalHost CRD plus static BMH/secret fixtures. No real BMCs are
# contacted — tnf_check_fencing_config only validates that the resources exist
# and that credential secrets carry username/password keys.
#
# The `check-stonith-status` and `diagnose-fencing-health` tasks additionally
# require pacemaker/corosync on the node hosts, which only exists on a real
# 2-node TNF bare metal cluster. Those tasks cannot be simulated with CRs and
# must be run against real TNF hardware.

TNF_FIXTURES_DIR := $(abspath $(CURDIR)/evals/tasks/tnf/fixtures/manifests)
TNF_FIXTURE_NAMESPACE ?= openshift-machine-api

.PHONY: tnf-eval-setup
tnf-eval-setup: kubectl ## Install TNF eval fixtures (BMH CRD + hosts + BMC secrets) for check-fencing-config
	$(KUBECTL) apply -f $(TNF_FIXTURES_DIR)/baremetalhost-crd.yaml
	$(KUBECTL) apply -f $(TNF_FIXTURES_DIR)/bmc-secrets.yaml
	$(KUBECTL) apply -f $(TNF_FIXTURES_DIR)/baremetalhosts.yaml

.PHONY: tnf-eval-cleanup
tnf-eval-cleanup: kubectl ## Remove TNF eval fixtures (leaves the CRD in place; pass CRD=true to remove it)
	$(KUBECTL) delete --ignore-not-found -f $(TNF_FIXTURES_DIR)/baremetalhosts.yaml
	$(KUBECTL) delete --ignore-not-found -f $(TNF_FIXTURES_DIR)/bmc-secrets.yaml
ifeq ($(CRD),true)
	$(KUBECTL) delete --ignore-not-found -f $(TNF_FIXTURES_DIR)/baremetalhost-crd.yaml
endif

.PHONY: tnf-eval-status
tnf-eval-status: kubectl ## Show TNF eval fixture resources
	$(KUBECTL) get baremetalhosts -n $(TNF_FIXTURE_NAMESPACE)
	$(KUBECTL) get secrets -n $(TNF_FIXTURE_NAMESPACE) bmc-master-0 bmc-master-1
