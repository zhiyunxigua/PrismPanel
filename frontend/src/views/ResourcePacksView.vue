<script setup>
import { computed, onMounted, onUnmounted, reactive, ref } from "vue";
import { Download, Layers, Play, RefreshCw, Save } from "lucide-vue-next";
import { ElMessage } from "element-plus";
import { request } from "../api";
import { apiURL } from "../runtime";
import { hasPermission } from "../session";

const canManage = computed(() => hasPermission("resourcepack.manage"));

const loading = ref(false);
const saving = ref(false);
const starting = ref(false);
const settings = ref(null);
const builds = ref([]);
const activeBuild = ref(null);
const loadError = ref("");

const form = reactive({
  github_repository: "",
  github_branch: "main",
  github_token: "",
  netease_email: "",
  netease_password: "",
  review_item_id: "",
  encrypt_item_id: "",
});

let pollTimer = null;

const building = computed(() => ["queued", "running"].includes(activeBuild.value?.status));
const behaviorCount = computed(() => (activeBuild.value?.packs || []).filter((item) => item.kind === "behavior").length);
const resourceCount = computed(() => (activeBuild.value?.packs || []).filter((item) => item.kind === "resource").length);

onMounted(load);
onUnmounted(stopPolling);

async function load(silent = false) {
  if (!silent) loading.value = true;
  loadError.value = "";
  try {
    const [settingsResult, buildsResult] = await Promise.all([
      request("/api/v1/resource-packs/settings"),
      request("/api/v1/resource-packs/builds"),
    ]);
    applySettings(settingsResult?.settings);
    builds.value = buildsResult?.items || [];
    if (!activeBuild.value && builds.value.length) await selectBuild(builds.value[0].id);
  } catch (error) {
    loadError.value = error.message;
    if (!silent) ElMessage.error(error.message);
  } finally {
    if (!silent) loading.value = false;
  }
}

function applySettings(view) {
  if (!view) return;
  settings.value = view;
  form.github_repository = view.github_repository || "";
  form.github_branch = view.github_branch || "main";
  form.github_token = "";
  form.netease_email = view.netease_email || "";
  form.netease_password = "";
  form.review_item_id = view.review_item_id || "";
  form.encrypt_item_id = view.encrypt_item_id || "";
}

async function saveSettings() {
  if (!canManage.value) return;
  saving.value = true;
  try {
    const payload = {
      github_repository: form.github_repository.trim(),
      github_branch: form.github_branch.trim(),
      github_token: form.github_token.trim(),
      netease_email: form.netease_email.trim(),
      netease_password: form.netease_password,
      review_item_id: form.review_item_id.trim(),
      encrypt_item_id: form.encrypt_item_id.trim(),
    };
    if (!payload.github_repository) {
      throw new Error("请填写 GitHub 仓库地址");
    }
    const result = await request("/api/v1/resource-packs/settings", {
      method: "PUT",
      body: JSON.stringify(payload),
    });
    applySettings(result?.settings);
    ElMessage.success("资源包配置已保存");
  } catch (error) {
    ElMessage.error(error.message);
  } finally {
    saving.value = false;
  }
}

async function startBuild() {
  if (!canManage.value || building.value) return;
  starting.value = true;
  try {
    const build = await request("/api/v1/resource-packs/builds", { method: "POST", body: "{}" });
    activeBuild.value = build;
    builds.value = [build, ...builds.value.filter((item) => item.id !== build.id)].slice(0, 10);
    ElMessage.success("已开始构建");
    schedulePoll(build.id);
  } catch (error) {
    ElMessage.error(error.message);
  } finally {
    starting.value = false;
  }
}

function schedulePoll(id) {
  stopPolling();
  pollTimer = window.setTimeout(() => void pollBuild(id), 1200);
}

async function pollBuild(id) {
  try {
    const build = await request(`/api/v1/resource-packs/builds/${encodeURIComponent(id)}`);
    if (activeBuild.value?.id === id) activeBuild.value = build;
    builds.value = builds.value.map((item) => (item.id === id ? build : item));
    if (["queued", "running"].includes(build.status)) {
      pollTimer = window.setTimeout(() => void pollBuild(id), 1200);
      return;
    }
    pollTimer = null;
    if (build.status === "succeeded") ElMessage.success("构建完成");
    else if (build.status === "failed") ElMessage.error(build.error || "构建失败");
  } catch (error) {
    pollTimer = null;
    ElMessage.error(error.message);
  }
}

function stopPolling() {
  if (pollTimer) {
    window.clearTimeout(pollTimer);
    pollTimer = null;
  }
}

async function selectBuild(id) {
  try {
    const build = await request(`/api/v1/resource-packs/builds/${encodeURIComponent(id)}`);
    activeBuild.value = build;
    if (["queued", "running"].includes(build.status)) schedulePoll(build.id);
  } catch (error) {
    ElMessage.error(error.message);
  }
}

async function downloadArtifact(artifact) {
  if (!activeBuild.value) return;
  const path = `/api/v1/resource-packs/builds/${encodeURIComponent(activeBuild.value.id)}`
    + `/artifacts/${encodeURIComponent(artifact.name)}`;
  try {
    const response = await fetch(apiURL(path), { credentials: "same-origin" });
    if (!response.ok) throw new Error(`下载失败（HTTP ${response.status}）`);
    const blob = await response.blob();
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = artifact.name;
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(url);
  } catch (error) {
    ElMessage.error(error.message);
  }
}

function formatSize(value) {
  const bytes = Number(value);
  if (!Number.isFinite(bytes) || bytes <= 0) return "-";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(2)} MiB`;
}

function formatDate(value) {
  if (!value) return "-";
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", second: "2-digit",
  }).format(new Date(value));
}

function formatDuration(ms) {
  const value = Number(ms);
  if (!Number.isFinite(value) || value <= 0) return "-";
  if (value < 1000) return `${value} ms`;
  return `${(value / 1000).toFixed(1)} s`;
}

function statusType(status) {
  return ({ queued: "info", running: "warning", succeeded: "success", failed: "danger" }[status] || "info");
}

function statusLabel(build) {
  return ({
    queued: "排队中",
    running: `构建中 · ${stageLabel(build.stage)}`,
    succeeded: "成功",
    failed: `失败 · ${stageLabel(build.stage)}`,
  }[build?.status] || "未知");
}

function stageLabel(stage) {
  return ({
    queued: "排队",
    fetching: "拉取仓库",
    collecting: "扫描资源包",
    packaging: "打包",
    done: "完成",
    prepare: "准备",
  }[stage] || stage || "-");
}

function kindLabel(kind) {
  return kind === "behavior" ? "行为包" : "资源包";
}
</script>

<template>
  <div class="content-stack">
    <div class="page-toolbar">
      <div class="page-heading">
        <span class="node-symbol"><Layers :size="18" /></span>
        <div>
          <h2>资源包</h2>
          <p>从 GitHub 拉取基岩版 addon，自动打出审核包与服务器包</p>
        </div>
      </div>
      <div class="toolbar-actions">
        <el-tooltip content="刷新">
          <el-button class="square-button" :loading="loading" aria-label="刷新" @click="load()">
            <RefreshCw v-if="!loading" :size="16" />
          </el-button>
        </el-tooltip>
        <el-button
          v-if="canManage"
          type="primary"
          :loading="starting || building"
          :disabled="building"
          @click="startBuild"
        >
          <Play :size="15" />立即构建
        </el-button>
      </div>
    </div>

    <el-alert v-if="loadError" type="error" :closable="false" show-icon :title="loadError" />

    <section class="data-section">
      <div class="section-title">
        <div><h3>构建配置</h3></div>
      </div>
      <el-form label-position="top" :disabled="!canManage">
        <div class="config-grid">
          <el-form-item label="GitHub 仓库">
            <el-input v-model="form.github_repository" placeholder="owner/repo 或 https://github.com/owner/repo" />
          </el-form-item>
          <el-form-item label="分支">
            <el-input v-model="form.github_branch" placeholder="main" />
          </el-form-item>
          <el-form-item label="访问令牌">
            <el-input
              v-model="form.github_token"
              type="password"
              show-password
              :placeholder="settings?.has_github_token ? '已配置，留空表示不修改' : '私有仓库需要填写'"
            />
          </el-form-item>
          <el-form-item label="网易账号">
            <el-input v-model="form.netease_email" placeholder="开发者平台账号" />
          </el-form-item>
          <el-form-item label="网易密码">
            <el-input
              v-model="form.netease_password"
              type="password"
              show-password
              :placeholder="settings?.has_netease_password ? '已配置，留空表示不修改' : '开发者平台密码'"
            />
          </el-form-item>
          <el-form-item label="审核用资源 ID">
            <el-input v-model="form.review_item_id" placeholder="提交审核的目标作品 ID" />
          </el-form-item>
          <el-form-item label="加密用资源 ID">
            <el-input v-model="form.encrypt_item_id" placeholder="上传待加密包的资源 ID" />
          </el-form-item>
        </div>
        <div v-if="canManage" class="form-actions">
          <el-button type="primary" :loading="saving" @click="saveSettings">
            <Save :size="15" />保存配置
          </el-button>
          <span v-if="settings?.updated_at" class="muted">上次保存：{{ formatDate(settings.updated_at) }}</span>
        </div>
      </el-form>
    </section>

    <section class="data-section">
      <div class="section-title">
        <div><h3>构建记录</h3></div>
        <span class="section-count">{{ builds.length }} 条</span>
      </div>
      <div class="table-frame">
        <el-table
          :data="builds"
          row-key="id"
          highlight-current-row
          @current-change="(row) => row && selectBuild(row.id)"
        >
          <el-table-column label="开始时间" min-width="165">
            <template #default="{ row }">{{ formatDate(row.started_at) }}</template>
          </el-table-column>
          <el-table-column label="状态" min-width="150">
            <template #default="{ row }">
              <el-tag :type="statusType(row.status)" effect="plain">{{ statusLabel(row) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="分支" min-width="100">
            <template #default="{ row }">{{ row.branch || "-" }}</template>
          </el-table-column>
          <el-table-column label="提交" min-width="100">
            <template #default="{ row }"><code>{{ row.commit ? row.commit.slice(0, 8) : "-" }}</code></template>
          </el-table-column>
          <el-table-column label="包数量" min-width="90">
            <template #default="{ row }">{{ (row.packs || []).length }}</template>
          </el-table-column>
          <el-table-column label="耗时" min-width="90">
            <template #default="{ row }">{{ formatDuration(row.duration_ms) }}</template>
          </el-table-column>
          <template #empty>
            <div class="table-empty"><Layers :size="24" /><span>还没有构建记录</span></div>
          </template>
        </el-table>
      </div>
    </section>

    <section v-if="activeBuild" class="data-section">
      <div class="section-title">
        <div><h3>构建详情</h3></div>
        <span class="section-count">
          {{ activeBuild.repository }}@{{ activeBuild.branch }}
        </span>
      </div>

      <el-alert
        v-if="activeBuild.status === 'failed'"
        type="error"
        :closable="false"
        show-icon
        :title="activeBuild.error || '构建失败'"
      />

      <div class="detail-summary">
        <div><span>状态</span><strong>{{ statusLabel(activeBuild) }}</strong></div>
        <div><span>识别包</span><strong>{{ behaviorCount }} 行为 / {{ resourceCount }} 资源</strong></div>
        <div><span>耗时</span><strong>{{ formatDuration(activeBuild.duration_ms) }}</strong></div>
        <div><span>提交</span><strong><code>{{ activeBuild.commit || "-" }}</code></strong></div>
      </div>

      <div v-if="activeBuild.artifacts?.length" class="artifact-list">
        <div v-for="artifact in activeBuild.artifacts" :key="artifact.name" class="artifact-card">
          <div>
            <strong>{{ artifact.name }}</strong>
            <small>{{ formatSize(artifact.size) }} · {{ artifact.sha256.slice(0, 12) }}…</small>
          </div>
          <el-button plain @click="downloadArtifact(artifact)">
            <Download :size="15" />下载
          </el-button>
        </div>
      </div>

      <div v-if="activeBuild.packs?.length" class="table-frame">
        <el-table :data="activeBuild.packs" row-key="name" max-height="320">
          <el-table-column label="包名" min-width="180" prop="name" />
          <el-table-column label="所属模组" min-width="130" prop="mod_dir" />
          <el-table-column label="类型" width="96">
            <template #default="{ row }">{{ kindLabel(row.kind) }}</template>
          </el-table-column>
          <el-table-column label="UUID" min-width="280">
            <template #default="{ row }"><code>{{ row.uuid }}</code></template>
          </el-table-column>
          <el-table-column label="可选" width="80">
            <template #default="{ row }">
              <el-tag v-if="row.optional" type="warning" effect="plain">可选</el-tag>
              <span v-else class="muted">-</span>
            </template>
          </el-table-column>
          <el-table-column label="文件数" width="86" prop="files" />
        </el-table>
      </div>

      <div v-if="activeBuild.skipped?.length" class="skip-list">
        <h4>已跳过</h4>
        <div v-for="item in activeBuild.skipped" :key="item.path" class="skip-row">
          <code>{{ item.path }}</code><span class="muted">{{ item.reason }}</span>
        </div>
      </div>

      <div v-if="activeBuild.log?.length" class="build-log">
        <div v-for="(line, index) in activeBuild.log" :key="index">{{ line }}</div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.page-heading {
  display: flex;
  align-items: center;
  gap: 10px;
}

.page-heading h2,
.page-heading p {
  margin: 0;
}

.page-heading p {
  margin-top: 3px;
  color: #778179;
  font-size: 11px;
}

.config-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
  gap: 4px 16px;
}

.form-actions {
  display: flex;
  align-items: center;
  gap: 12px;
}

.artifact-list {
  display: grid;
  gap: 8px;
  margin: 12px 0;
}

.artifact-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 14px;
  border: 1px solid var(--app-border);
  border-radius: 6px;
  background: var(--app-surface);
}

.artifact-card strong {
  display: block;
}

.artifact-card small {
  color: #778179;
}

.skip-list {
  margin-top: 12px;
}

.skip-list h4 {
  margin: 0 0 6px;
  font-size: 12px;
}

.skip-row {
  display: flex;
  gap: 12px;
  font-size: 12px;
}

.build-log {
  margin-top: 12px;
  padding: 10px 12px;
  border: 1px solid var(--app-border);
  border-radius: 6px;
  background: var(--app-surface);
  font-family: Consolas, "Courier New", monospace;
  font-size: 12px;
  line-height: 1.7;
  max-height: 200px;
  overflow: auto;
}

.muted {
  color: #778179;
}
</style>
