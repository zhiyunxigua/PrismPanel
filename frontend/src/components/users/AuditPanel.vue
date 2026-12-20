<script setup>
import { onMounted, reactive, ref } from "vue";
import { useRoute } from "vue-router";
import { FileClock, KeyRound, MonitorSmartphone, RefreshCw, Search } from "lucide-vue-next";
import { ElMessage } from "element-plus";
import { request } from "../../api";
import { auditActionLabel, authLabels, clientLabels, riskLabels, riskTypes } from "../../audit";

const route = useRoute();
const loading = ref(false);
const items = ref([]);
const total = ref(0);
const actions = ref([]);
const selected = ref(null);
const detailOpen = ref(false);
const filters = reactive({
  search: "",
  action: "",
  riskLevel: "",
  authMethod: "",
  client: "",
  success: "",
  alertOnly: false,
  range: [],
  page: 1,
  pageSize: 20,
});

async function load() {
  loading.value = true;
  const query = new URLSearchParams({ page: String(filters.page), page_size: String(filters.pageSize) });
  if (filters.search) query.set("search", filters.search);
  if (filters.action) query.set("action", filters.action);
  if (filters.riskLevel) query.set("risk_level", filters.riskLevel);
  if (filters.authMethod) query.set("auth_method", filters.authMethod);
  if (filters.client) query.set("client", filters.client);
  if (filters.success !== "") query.set("success", filters.success);
  if (filters.alertOnly) query.set("alert", "true");
  if (Array.isArray(filters.range) && filters.range.length === 2) {
    query.set("from", new Date(filters.range[0]).toISOString());
    query.set("to", new Date(new Date(filters.range[1]).getTime() + 86400000).toISOString());
  }
  try {
    const data = await request("/api/v1/audit?" + query);
    items.value = data.items;
    total.value = data.total;
  } catch (error) {
    ElMessage.error(error.message);
  } finally {
    loading.value = false;
  }
}

async function loadActions() {
  try {
    const data = await request("/api/v1/audit/actions");
    actions.value = data.items || [];
  } catch {
    actions.value = [];
  }
}

function search() {
  filters.page = 1;
  load();
}

function resetFilters() {
  Object.assign(filters, {
    search: "", action: "", riskLevel: "", authMethod: "", client: "", success: "",
    alertOnly: false, range: [], page: 1,
  });
  load();
}

function showDetail(row) {
  selected.value = row;
  detailOpen.value = true;
}

function formatDate(value) {
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", second: "2-digit",
  }).format(new Date(value));
}

function alertLabel(row) {
  if (!row.alert) return "";
  return row.alert_severity === "critical" ? "严重" : "警告";
}

onMounted(() => {
  if (typeof route.query.action === "string" && route.query.action) {
    filters.action = route.query.action;
  }
  if (typeof route.query.search === "string" && route.query.search) {
    filters.search = route.query.search;
  }
  load();
  loadActions();
});
</script>

<template>
  <div class="panel-stack">
    <div class="table-toolbar audit-filters">
      <el-input v-model="filters.search" class="search-input" placeholder="搜索用户、资源或 ID" clearable @keyup.enter="search" @clear="search">
        <template #prefix><Search :size="16" /></template>
      </el-input>
      <el-select v-model="filters.action" class="status-filter" placeholder="全部动作" clearable filterable @change="search">
        <el-option v-for="action in actions" :key="action" :label="action" :value="action" />
      </el-select>
      <el-select v-model="filters.riskLevel" class="status-filter" placeholder="全部风险" clearable @change="search">
        <el-option label="普通" value="normal" />
        <el-option label="高风险" value="high" />
        <el-option label="严重" value="critical" />
      </el-select>
      <el-select v-model="filters.authMethod" class="status-filter" placeholder="全部来源" clearable @change="search">
        <el-option label="面板" value="password" />
        <el-option label="API KEY" value="api_key" />
        <el-option label="匿名" value="anonymous" />
      </el-select>
      <el-select v-model="filters.client" class="status-filter" placeholder="全部客户端" clearable @change="search">
        <el-option label="浏览器" value="web" />
        <el-option label="Windows 客户端" value="winapp" />
        <el-option label="API" value="api" />
      </el-select>
      <el-select v-model="filters.success" class="status-filter" placeholder="全部结果" clearable @change="search">
        <el-option label="成功" value="true" /><el-option label="失败" value="false" />
      </el-select>
      <el-checkbox v-model="filters.alertOnly" class="audit-alert-switch" @change="search">只看告警</el-checkbox>
      <el-date-picker
        v-model="filters.range"
        type="daterange"
        class="audit-range"
        start-placeholder="开始日期"
        end-placeholder="结束日期"
        unlink-panels
        @change="search"
      />
      <el-tooltip content="刷新"><el-button class="square-button" :loading="loading" aria-label="刷新" @click="load"><RefreshCw v-if="!loading" :size="16" /></el-button></el-tooltip>
      <el-button text @click="resetFilters">重置</el-button>
    </div>
    <div class="table-frame">
      <el-table v-loading="loading" :data="items" row-key="id" @row-click="showDetail">
        <el-table-column label="时间" width="176"><template #default="{ row }">{{ formatDate(row.created_at) }}</template></el-table-column>
        <el-table-column label="操作人" min-width="140"><template #default="{ row }"><strong>{{ row.actor_display_name }}</strong><small class="block muted">{{ row.actor_username }}</small></template></el-table-column>
        <el-table-column label="来源" width="126">
          <template #default="{ row }">
            <el-tag :type="row.auth_method === 'api_key' ? 'warning' : 'info'" effect="plain" size="small">
              <KeyRound v-if="row.auth_method === 'api_key'" :size="12" />
              <MonitorSmartphone v-else :size="12" />
              {{ authLabels[row.auth_method] || row.auth_method || "面板" }}
            </el-tag>
            <small v-if="row.client" class="block muted">{{ clientLabels[row.client] || row.client }}</small>
          </template>
        </el-table-column>
        <el-table-column label="动作" min-width="190">
          <template #default="{ row }">
            <strong class="audit-action-label">{{ auditActionLabel(row.action) }}</strong>
            <small class="block muted"><code>{{ row.action }}</code></small>
          </template>
        </el-table-column>
        <el-table-column label="资源" min-width="160"><template #default="{ row }">{{ row.resource_name || row.resource_id || "-" }}</template></el-table-column>
        <el-table-column label="风险" width="90"><template #default="{ row }"><el-tag :type="riskTypes[row.risk_level]" effect="plain" size="small">{{ riskLabels[row.risk_level] }}</el-tag></template></el-table-column>
        <el-table-column label="告警" width="86">
          <template #default="{ row }">
            <el-tag
              v-if="row.alert"
              :type="row.alert_severity === 'critical' ? 'danger' : 'warning'"
              effect="dark"
              size="small"
            >
              {{ alertLabel(row) }}
            </el-tag>
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
        <el-table-column label="结果" width="82"><template #default="{ row }"><el-tag :type="row.success ? 'success' : 'danger'" effect="plain" size="small">{{ row.success ? "成功" : "失败" }}</el-tag></template></el-table-column>
        <template #empty><div class="table-empty"><FileClock :size="24" /><span>暂无操作日志</span></div></template>
      </el-table>
    </div>
    <el-pagination v-if="total > filters.pageSize" v-model:current-page="filters.page" class="table-pagination" layout="total, prev, pager, next" :page-size="filters.pageSize" :total="total" @current-change="load" />
  </div>

  <el-drawer v-model="detailOpen" title="操作详情" size="min(560px, 94vw)">
    <el-descriptions v-if="selected" :column="1" border>
      <el-descriptions-item label="请求 ID"><code>{{ selected.request_id }}</code></el-descriptions-item>
      <el-descriptions-item label="动作"><code>{{ selected.action }}</code></el-descriptions-item>
      <el-descriptions-item label="操作人">{{ selected.actor_display_name }} ({{ selected.actor_username }})</el-descriptions-item>
      <el-descriptions-item label="来源">
        {{ authLabels[selected.auth_method] || selected.auth_method || "面板" }}
        <span v-if="selected.client"> · {{ clientLabels[selected.client] || selected.client }}</span>
      </el-descriptions-item>
      <el-descriptions-item v-if="selected.credential_id" label="API Key ID"><code>{{ selected.credential_id }}</code></el-descriptions-item>
      <el-descriptions-item label="来源 IP">{{ selected.source_ip }}</el-descriptions-item>
      <el-descriptions-item label="资源">{{ selected.resource_type }} / {{ selected.resource_name || selected.resource_id || "-" }}</el-descriptions-item>
      <el-descriptions-item label="结果">{{ selected.success ? "成功" : "失败 · " + selected.error_code }}</el-descriptions-item>
      <el-descriptions-item v-if="selected.alert" label="告警">
        <el-tag :type="selected.alert_severity === 'critical' ? 'danger' : 'warning'" effect="dark" size="small">
          {{ alertLabel(selected) }}
        </el-tag>
      </el-descriptions-item>
      <el-descriptions-item label="时间">{{ formatDate(selected.created_at) }}</el-descriptions-item>
      <el-descriptions-item label="User-Agent">{{ selected.user_agent || "-" }}</el-descriptions-item>
    </el-descriptions>
    <pre v-if="selected?.detail" class="json-detail">{{ JSON.stringify(selected.detail, null, 2) }}</pre>
  </el-drawer>
</template>
