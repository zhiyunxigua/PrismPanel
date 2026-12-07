<script setup>
import { computed, onMounted, reactive, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Check, Clock, RefreshCw, Search, Send, ShieldCheck, X } from "lucide-vue-next";
import { request } from "../api";
import { sessionState } from "../session";

const isSuperAdmin = computed(() => sessionState.user?.group_code === "super_admin");

const statusLabels = {
  pending: "未处理",
  processing: "处理中",
  waiting_player: "等待玩家",
  resolved: "已解决",
  rejected: "已驳回",
  withdrawn: "已撤回",
};
const statusTypes = {
  pending: "warning",
  processing: "primary",
  waiting_player: "info",
  resolved: "success",
  rejected: "danger",
  withdrawn: "info",
};
const terminalStatuses = new Set(["resolved", "rejected", "withdrawn"]);
const knownTypeLabels = {
  bug: "游戏 Bug",
  feedback: "建议反馈",
  report: "举报投诉",
  appeal: "申诉",
  other: "其他",
};
const transitions = {
  pending: ["processing", "waiting_player", "resolved", "rejected"],
  processing: ["waiting_player", "resolved", "rejected"],
  waiting_player: ["pending", "processing", "resolved", "rejected"],
};

const loading = ref(false);
const counts = reactive({ pending: 0, processing: 0, waiting_player: 0, resolved: 0, rejected: 0, withdrawn: 0, total: 0 });
const tickets = ref([]);
const types = ref([]);
const operators = ref([]);
const myPlayer = ref(null);
const canAssign = ref(false);
const canGrant = ref(false);
const canReply = ref(false);
const filters = reactive({ type: "", progress: "", assignee: "", search: "" });

const detailOpen = ref(false);
const detailLoading = ref(false);
const detail = ref(null);
const messages = ref([]);
const replyBody = ref("");
const actionLoading = ref("");
const assignUserId = ref("");

const grantOpen = ref(false);
const grantLoading = ref(false);
const grantSaving = ref(false);
const grantUserID = ref("");
const grantRows = ref([]);

const grantUser = computed(() => operators.value.find((item) => item.user_id === grantUserID.value) || null);
const assignableOperators = computed(() => operators.value.filter((item) => item.player_uuid));
const activeDetail = computed(() => detail.value || null);
const detailTerminal = computed(() => Boolean(activeDetail.value && terminalStatuses.has(activeDetail.value.progress)));
const canAct = computed(() => Boolean(activeDetail.value?.can_handle && !detailTerminal.value));
const progressChoices = computed(() => (activeDetail.value ? transitions[activeDetail.value.progress] || [] : []));

function typeLabel(value) {
  return knownTypeLabels[value] || value || "未分类";
}

function statusLabel(value) {
  return statusLabels[value] || value || "--";
}

function formatDate(value) {
  if (!value) return "--";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "--";
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit",
  }).format(date);
}

function assigneeLabel(ticket) {
  if (ticket?.assignee_user) {
    return ticket.assignee_user.display_name || ticket.assignee_user.username || ticket.assignee_user.player_name || ticket.assignee_user.player_uuid;
  }
  return ticket?.assigned_admin || "未分配";
}

function playerLabel(ticket) {
  return ticket?.player_uuid || "--";
}

function messageSender(message) {
  if (message?.sender_display) return message.sender_display;
  if (message?.type === "admin") return "客服";
  if (message?.type === "system") return "系统";
  return "玩家";
}

function messagePages(message) {
  return Array.isArray(message?.pages) ? message.pages : [];
}

async function loadTickets() {
  if (loading.value) return;
  loading.value = true;
  try {
    const query = new URLSearchParams();
    if (filters.type) query.set("type", filters.type);
    if (filters.progress) query.set("progress", filters.progress);
    if (filters.assignee) query.set("assignee", filters.assignee);
    if (filters.search.trim()) query.set("search", filters.search.trim());
    const data = await request(`/api/v1/tickets?${query.toString()}`);
    tickets.value = data?.tickets || [];
    types.value = data?.types || [];
    Object.assign(counts, {
      pending: 0, processing: 0, waiting_player: 0, resolved: 0, rejected: 0, withdrawn: 0, total: 0,
      ...(data?.counts || {}),
    });
    myPlayer.value = data?.my_player || null;
    canAssign.value = Boolean(data?.can_assign);
    canGrant.value = Boolean(data?.can_grant);
    canReply.value = Boolean(data?.can_reply);
  } catch (error) {
    ElMessage.error(error.message || "加载工单失败");
  } finally {
    loading.value = false;
  }
}

async function loadOperators() {
  if (!isSuperAdmin.value) return;
  try {
    const data = await request("/api/v1/ticket-grants");
    operators.value = data?.operators || [];
  } catch (error) {
    ElMessage.error(error.message || "加载工单处理人失败");
  }
}

function quickFilter(progress) {
  filters.progress = filters.progress === progress ? "" : progress;
  loadTickets();
}

function resetFilters() {
  Object.assign(filters, { type: "", progress: "", assignee: "", search: "" });
  loadTickets();
}

async function openDetail(ticket) {
  detailOpen.value = true;
  detailLoading.value = true;
  detail.value = null;
  messages.value = [];
  replyBody.value = "";
  assignUserId.value = "";
  try {
    const data = await request(`/api/v1/tickets/${ticket.id}`);
    detail.value = data?.ticket || null;
    messages.value = data?.messages || [];
    assignUserId.value = detail.value?.assignee_user?.user_id || "";
  } catch (error) {
    ElMessage.error(error.message || "加载工单详情失败");
    detailOpen.value = false;
  } finally {
    detailLoading.value = false;
  }
}

async function reloadDetail() {
  if (!detail.value?.id) return;
  const data = await request(`/api/v1/tickets/${detail.value.id}`);
  detail.value = data?.ticket || null;
  messages.value = data?.messages || [];
  assignUserId.value = detail.value?.assignee_user?.user_id || "";
}

async function submitReply() {
  if (!detail.value?.id || !replyBody.value.trim() || actionLoading.value) return;
  actionLoading.value = "reply";
  try {
    await request(`/api/v1/tickets/${detail.value.id}/reply`, {
      method: "POST",
      body: JSON.stringify({ body: replyBody.value.trim() }),
    });
    ElMessage.success("回复已发送");
    replyBody.value = "";
    await reloadDetail();
    await loadTickets();
  } catch (error) {
    ElMessage.error(error.message || "回复失败");
  } finally {
    actionLoading.value = "";
  }
}

async function changeProgress(progress) {
  if (!detail.value?.id || actionLoading.value) return;
  const label = statusLabel(progress);
  try {
    await ElMessageBox.confirm(`将工单 ${detail.value.reference || ""} 标记为“${label}”？`, "更新工单状态", {
      type: "warning", confirmButtonText: "确认", cancelButtonText: "取消",
    });
  } catch {
    return;
  }
  actionLoading.value = progress;
  try {
    await request(`/api/v1/tickets/${detail.value.id}/progress`, {
      method: "POST",
      body: JSON.stringify({ progress }),
    });
    ElMessage.success(`工单已标记为${label}`);
    await reloadDetail();
    await loadTickets();
  } catch (error) {
    ElMessage.error(error.message || "更新状态失败");
  } finally {
    actionLoading.value = "";
  }
}

async function assignTicket() {
  if (!detail.value?.id || actionLoading.value) return;
  actionLoading.value = "assign";
  try {
    await request(`/api/v1/tickets/${detail.value.id}/assign`, {
      method: "POST",
      body: JSON.stringify({ user_id: assignUserId.value }),
    });
    ElMessage.success(assignUserId.value ? "工单已分配" : "已取消分配");
    await reloadDetail();
    await loadTickets();
  } catch (error) {
    ElMessage.error(error.message || "分配失败");
  } finally {
    actionLoading.value = "";
  }
}

function openGrants() {
  grantOpen.value = true;
  grantLoading.value = true;
  loadOperators().finally(() => {
    grantLoading.value = false;
    if (operators.value.length && !grantUserID.value) {
      selectGrantUser(operators.value[0].user_id);
    } else if (grantUserID.value) {
      selectGrantUser(grantUserID.value);
    }
  });
}

function selectGrantUser(userID) {
  grantUserID.value = userID;
  const user = operators.value.find((item) => item.user_id === userID);
  grantRows.value = (user?.grants || []).map((grant) => ({
    ticket_type: grant.ticket_type || "*",
    player_uuid: grant.player_uuid || "",
  }));
}

function addGrantRow() {
  grantRows.value.push({ ticket_type: "*", player_uuid: "" });
}

function removeGrantRow(index) {
  grantRows.value.splice(index, 1);
}

async function saveGrants() {
  if (!grantUserID.value || grantSaving.value) return;
  grantSaving.value = true;
  try {
    const data = await request(`/api/v1/ticket-grants/${grantUserID.value}`, {
      method: "PUT",
      body: JSON.stringify({
        grants: grantRows.value
          .filter((row) => row.ticket_type)
          .map((row) => ({ ticket_type: row.ticket_type, player_uuid: row.player_uuid.trim() })),
      }),
    });
    operators.value = data?.operators || operators.value;
    selectGrantUser(grantUserID.value);
    ElMessage.success("工单处理权限已保存");
  } catch (error) {
    ElMessage.error(error.message || "保存权限失败");
  } finally {
    grantSaving.value = false;
  }
}

onMounted(async () => {
  await loadTickets();
  if (isSuperAdmin.value) loadOperators();
});
</script>

<template>
  <div class="content-stack ticket-page">
    <div class="page-toolbar">
      <div>
        <h2>工单</h2>
        <p>查看玩家提交的工单，回复、流转状态并分配处理人</p>
      </div>
      <div class="ticket-toolbar-actions">
        <el-button v-if="canGrant" text type="primary" @click="openGrants"><ShieldCheck :size="15" /> 处理权限</el-button>
        <el-button text :loading="loading" @click="loadTickets"><RefreshCw :size="15" /> 刷新</el-button>
      </div>
    </div>

    <div class="ticket-overview">
      <button class="ticket-stat ticket-stat-pending" :class="{ active: filters.progress === 'pending' }" @click="quickFilter('pending')">
        <span>未处理工单</span>
        <strong>{{ counts.pending }}</strong>
      </button>
      <button class="ticket-stat" :class="{ active: filters.progress === 'processing' }" @click="quickFilter('processing')">
        <span>处理中</span>
        <strong>{{ counts.processing }}</strong>
      </button>
      <button class="ticket-stat" :class="{ active: filters.progress === 'waiting_player' }" @click="quickFilter('waiting_player')">
        <span>等待玩家</span>
        <strong>{{ counts.waiting_player }}</strong>
      </button>
      <div class="ticket-stat ticket-stat-mine">
        <span>我的玩家</span>
        <strong>{{ myPlayer?.player_name || myPlayer?.player_uuid || "未绑定" }}</strong>
      </div>
    </div>

    <section class="data-section ticket-list-section">
      <div class="ticket-filters">
        <el-select v-model="filters.type" clearable placeholder="全部分类" style="width: 150px" @change="loadTickets">
          <el-option v-for="type in types" :key="type" :label="typeLabel(type)" :value="type" />
        </el-select>
        <el-select v-model="filters.progress" clearable placeholder="全部状态" style="width: 140px" @change="loadTickets">
          <el-option v-for="(label, value) in statusLabels" :key="value" :label="label" :value="value" />
        </el-select>
        <el-select v-if="canAssign" v-model="filters.assignee" clearable placeholder="全部处理人" style="width: 190px" @change="loadTickets">
          <el-option v-for="operator in assignableOperators" :key="operator.user_id" :label="operator.display_name || operator.username" :value="operator.user_id" />
        </el-select>
        <el-input v-model="filters.search" clearable placeholder="搜索工单号、标题、玩家 UUID" style="width: min(320px, 40vw)" @keyup.enter="loadTickets" />
        <el-button text @click="loadTickets"><Search :size="15" /> 筛选</el-button>
        <el-button text @click="resetFilters">重置</el-button>
      </div>

      <div v-loading="loading" class="table-frame">
        <el-table :data="tickets" row-key="id" stripe empty-text="暂无可查看的工单">
          <el-table-column label="工单号" width="120">
            <template #default="scope"><strong>{{ scope.row.reference || `#${scope.row.id}` }}</strong></template>
          </el-table-column>
          <el-table-column prop="title" label="标题" min-width="220" show-overflow-tooltip />
          <el-table-column label="分类" width="120">
            <template #default="scope"><el-tag effect="plain">{{ typeLabel(scope.row.type) }}</el-tag></template>
          </el-table-column>
          <el-table-column label="提交玩家" min-width="180" show-overflow-tooltip>
            <template #default="scope"><span class="ticket-mono">{{ playerLabel(scope.row) }}</span></template>
          </el-table-column>
          <el-table-column label="状态" width="110">
            <template #default="scope"><el-tag :type="statusTypes[scope.row.progress] || 'info'" effect="plain">{{ statusLabel(scope.row.progress) }}</el-tag></template>
          </el-table-column>
          <el-table-column label="处理人" min-width="150" show-overflow-tooltip>
            <template #default="scope">{{ assigneeLabel(scope.row) }}</template>
          </el-table-column>
          <el-table-column label="更新时间" width="165">
            <template #default="scope">{{ formatDate(scope.row.updated_at) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="90" fixed="right">
            <template #default="scope"><el-button text type="primary" @click="openDetail(scope.row)">查看</el-button></template>
          </el-table-column>
        </el-table>
      </div>
    </section>

    <el-drawer v-model="detailOpen" size="min(720px, 94vw)" :with-header="false">
      <div v-loading="detailLoading" class="ticket-detail">
        <template v-if="activeDetail">
          <div class="ticket-detail-head">
            <div>
              <span class="ticket-detail-ref">{{ activeDetail.reference || `#${activeDetail.id}` }}</span>
              <h3>{{ activeDetail.title }}</h3>
            </div>
            <div class="ticket-detail-head-actions">
              <el-tag :type="statusTypes[activeDetail.progress] || 'info'" effect="dark">{{ statusLabel(activeDetail.progress) }}</el-tag>
              <el-button text @click="detailOpen = false">关闭</el-button>
            </div>
          </div>

          <el-descriptions :column="2" border class="ticket-detail-meta">
            <el-descriptions-item label="分类">{{ typeLabel(activeDetail.type) }}</el-descriptions-item>
            <el-descriptions-item label="提交玩家"><span class="ticket-mono">{{ activeDetail.player_uuid }}</span></el-descriptions-item>
            <el-descriptions-item label="目标玩家">{{ activeDetail.target_uuid || "--" }}</el-descriptions-item>
            <el-descriptions-item label="处理人">{{ assigneeLabel(activeDetail) }}</el-descriptions-item>
            <el-descriptions-item label="创建时间">{{ formatDate(activeDetail.created_at) }}</el-descriptions-item>
            <el-descriptions-item label="更新时间">{{ formatDate(activeDetail.updated_at) }}</el-descriptions-item>
          </el-descriptions>

          <section class="ticket-detail-section">
            <h4>工单内容与沟通记录</h4>
            <p v-if="!messages.length" class="ticket-content">{{ activeDetail.content || "（无内容）" }}</p>
            <el-timeline v-else>
              <el-timeline-item v-for="message in messages" :key="message.mail_id" :timestamp="formatDate(message.created_at)" placement="top">
                <div class="ticket-message">
                  <strong>{{ messageSender(message) }}</strong>
                  <p v-for="(page, index) in messagePages(message)" :key="index">{{ page }}</p>
                </div>
              </el-timeline-item>
            </el-timeline>
          </section>

          <section v-if="canAct" class="ticket-detail-section">
            <h4>回复玩家</h4>
            <el-alert v-if="!canReply" title="当前账号还没有绑定玩家，无法以客服身份回复工单。" type="warning" :closable="false" show-icon />
            <template v-else>
              <el-input v-model="replyBody" type="textarea" :rows="4" maxlength="8192" show-word-limit placeholder="输入回复内容，发送后会以工单消息形式投递给玩家" />
              <div class="ticket-detail-actions">
                <el-button type="primary" :loading="actionLoading === 'reply'" :disabled="!replyBody.trim()" @click="submitReply"><Send :size="15" /> 发送回复</el-button>
              </div>
            </template>
          </section>

          <section v-if="canAct" class="ticket-detail-section">
            <h4>流转状态</h4>
            <div class="ticket-progress-actions">
              <el-button v-for="progress in progressChoices" :key="progress" :type="progress === 'resolved' ? 'success' : progress === 'rejected' ? 'danger' : 'default'" :loading="actionLoading === progress" @click="changeProgress(progress)">
                <Check v-if="progress === 'resolved'" :size="14" />
                <X v-else-if="progress === 'rejected'" :size="14" />
                <Clock v-else :size="14" />
                {{ statusLabel(progress) }}
              </el-button>
            </div>
          </section>

          <section v-if="canAssign && !detailTerminal" class="ticket-detail-section">
            <h4>分配处理人</h4>
            <div class="ticket-assign-row">
              <el-select v-model="assignUserId" clearable placeholder="选择已绑定玩家的面板用户（留空=不分配）" style="flex: 1">
                <el-option v-for="operator in assignableOperators" :key="operator.user_id" :label="`${operator.display_name || operator.username}（${operator.player_name || operator.player_uuid}）`" :value="operator.user_id" />
              </el-select>
              <el-button type="primary" :loading="actionLoading === 'assign'" @click="assignTicket">保存分配</el-button>
            </div>
          </section>

          <div v-if="detailTerminal" class="ticket-terminal-note">该工单已完成，仅可查看记录。</div>
        </template>
      </div>
    </el-drawer>

    <el-dialog v-model="grantOpen" title="工单处理权限" width="min(760px, 94vw)">
      <div v-loading="grantLoading" class="grant-dialog">
        <el-select v-model="grantUserID" filterable placeholder="选择面板用户" style="width: 100%" @change="selectGrantUser">
          <el-option v-for="operator in operators" :key="operator.user_id" :label="`${operator.display_name || operator.username}${operator.player_uuid ? `（${operator.player_name || operator.player_uuid}）` : '（未绑定玩家）'}`" :value="operator.user_id" />
        </el-select>
        <div v-if="grantUser" class="grant-user-hint">
          <span>绑定玩家：{{ grantUser.player_name || grantUser.player_uuid || "未绑定" }}</span>
          <span>未绑定玩家的账号只能查看/流转状态，不能回复工单。</span>
        </div>
        <div class="grant-rows">
          <div v-for="(row, index) in grantRows" :key="index" class="grant-row">
            <el-select v-model="row.ticket_type" allow-create filterable default-first-option style="width: 220px">
              <el-option label="全部分类" value="*" />
              <el-option v-for="type in types" :key="type" :label="typeLabel(type)" :value="type" />
            </el-select>
            <el-select v-model="row.player_uuid" filterable clearable allow-create default-first-option placeholder="全部玩家（可输入 UUID）" style="flex: 1">
              <el-option v-for="operator in assignableOperators" :key="operator.player_uuid" :label="`${operator.player_name || operator.player_uuid}（${operator.display_name || operator.username}）`" :value="operator.player_uuid" />
            </el-select>
            <el-button text type="danger" @click="removeGrantRow(index)">删除</el-button>
          </div>
          <div v-if="!grantRows.length" class="grant-tip">该用户目前没有工单处理权限。</div>
          <el-button text type="primary" @click="addGrantRow">+ 添加授权</el-button>
        </div>
        <p class="grant-tip">按分类授权会允许处理该分类下所有玩家的工单；填写玩家 UUID 则只允许处理该玩家提交的工单。</p>
      </div>
      <template #footer>
        <el-button @click="grantOpen = false">关闭</el-button>
        <el-button type="primary" :loading="grantSaving" :disabled="!grantUserID" @click="saveGrants">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.ticket-toolbar-actions { display: flex; align-items: center; gap: 8px; }
.ticket-overview { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px; }
.ticket-stat { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; padding: 16px 18px; border: 1px solid var(--app-border); background: var(--app-surface); color: inherit; text-align: left; cursor: default; }
.ticket-stat-pending, .ticket-stat:not(.ticket-stat-mine) { cursor: pointer; }
.ticket-stat span { color: var(--app-text-muted); font-size: 13px; }
.ticket-stat strong { font-size: 26px; line-height: 1.1; }
.ticket-stat.active { border-color: var(--el-color-primary); box-shadow: inset 0 0 0 1px var(--el-color-primary); }
.ticket-stat-mine strong { font-size: 15px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 100%; }
.ticket-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 12px; }
.ticket-mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px; }
.ticket-detail { display: grid; gap: 18px; padding: 4px 2px 12px; }
.ticket-detail-head { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; }
.ticket-detail-head-actions { display: flex; align-items: center; gap: 8px; }
.ticket-detail-head h3 { margin: 4px 0 0; font-size: 20px; }
.ticket-detail-ref { color: var(--app-text-muted); font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px; }
.ticket-detail-section h4 { margin: 0 0 8px; font-size: 14px; }
.ticket-content { margin: 0; padding: 12px; background: var(--app-surface-soft, rgba(127, 127, 127, .08)); white-space: pre-wrap; line-height: 1.7; }
.ticket-message { padding: 8px 12px; border: 1px solid var(--app-border); background: var(--app-surface); }
.ticket-message strong { font-size: 13px; }
.ticket-message p { margin: 6px 0 0; white-space: pre-wrap; line-height: 1.6; }
.ticket-muted { color: var(--app-text-muted); font-size: 13px; }
.ticket-detail-actions, .ticket-progress-actions { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 10px; }
.ticket-assign-row { display: flex; gap: 8px; }
.ticket-terminal-note { padding: 10px 12px; border: 1px solid var(--app-border); color: var(--app-text-muted); font-size: 13px; }
.grant-dialog { display: grid; gap: 12px; }
.grant-user-hint { display: flex; flex-wrap: wrap; gap: 8px 18px; color: var(--app-text-muted); font-size: 13px; }
.grant-rows { display: grid; gap: 8px; }
.grant-row { display: flex; align-items: center; gap: 8px; }
.grant-tip { margin: 0; color: var(--app-text-muted); font-size: 12px; line-height: 1.6; }
@media (max-width: 900px) {
  .ticket-overview { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
