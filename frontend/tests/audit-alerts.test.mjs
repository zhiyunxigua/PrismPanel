import assert from "node:assert/strict";
import test from "node:test";
import { alertLabel, criticalAlerts } from "../src/audit.js";

test("only critical alerts are actionable in overview and bell", () => {
  const warning = { severity: "high" };
  const critical = { severity: "critical" };
  assert.deepEqual(criticalAlerts([warning], 1), { items: [], total: 0 });
  assert.deepEqual(criticalAlerts([warning, critical], 2), { items: [critical], total: 1 });
  assert.equal(criticalAlerts([critical], 25).total, 25);
});

test("user logs retain warning and critical labels independently of risk level", () => {
  assert.equal(alertLabel({ alert: true, alert_severity: "high" }), "警告");
  assert.equal(alertLabel({ alert: true, alert_severity: "critical" }), "严重");
  assert.equal(alertLabel({ risk_level: "high" }), "");
});
