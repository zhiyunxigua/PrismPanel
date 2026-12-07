<script setup>
import { computed, reactive, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Link2, RefreshCw, Search, Send, UserRound } from "lucide-vue-next";
import { request } from "../api";
import { hasPermission } from "../session";

const lookupKinds = [
  { value: "uuid", label: "UUID" },
  { value: "uid", label: "UID" },
  { value: "xuid", label: "XUID" },
  { value: "name", label: "游戏昵称" },
];
const form = reactive({ by: "uuid", value: "" });
const loading = ref(false);
const ordersLoading = ref(false);
const profile = ref(null);
const identities = ref([]);
const orders = ref([]);
const activeTab = ref("orders");
const notifying = ref("");
const binding = ref(null);
const bindingDialogOpen = ref(false);
const bindingUsers = ref([]);
const bindingUserID = ref("");
const bindingSaving = ref(false);
const canBind = computed(() => hasPermission("user.update"));

const sortedOrders = computed(() => [...orders.value].sort((a, b) => {
  const timeDiff = Number(b?.buy_time || 0) - Number(a?.buy_time || 0);
  if (timeDiff !== 0) return timeDiff;
  return String(b?.order_id || "").localeCompare(String(a?.order_id || ""));
}));

function formatTime(value) {
  const timestamp = Number(value);
  if (!Number.isFinite(timestamp) || timestamp <= 0) return "--";
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", second: "2-digit",
  }).format(new Date(timestamp * 1000));
}

function formatNumber(value) {
  const number = Number(value);
  return Number.isFinite(number) ? number.toLocaleString("zh-CN") : "--";
}

function rawCommand(order) {
  const raw = parseRaw(order);
  return order?.cmd || order?.raw_cmd || order?.item_key || raw?.cmd || "--";
}

function rawQuantity(order) {
  const raw = parseRaw(order);
  return order?.item_num ?? order?.purchase_quantity ?? raw?.item_num ?? "--";
}

function rawGroup(order) {
  const raw = parseRaw(order);
  return order?.group ?? raw?.group ?? "--";
}

function parseRaw(order) {
  if (!order?.raw) return {};
  if (typeof order.raw === "object") return order.raw;
  try { return JSON.parse(order.raw); } catch { return {}; }
}

function rawInfo(order) {
  const raw = parseRaw(order);
  return Object.keys(raw).length ? JSON.stringify(raw) : "--";
}

function isReceived(order) {
  return Boolean(order?.is_received || order?.completed || order?.status === "SHIPPED_NO_GRANT" || order?.status === "COMPLETED");
}

function clearResult() {
  profile.value = null;
  identities.value = [];
  orders.value = [];
  binding.value = null;
  activeTab.value = "orders";
}

async function searchPlayer() {
  const value = form.value.trim();
  if (!value || loading.value) return;
  loading.value = true;
  clearResult();
  try {
    profile.value = await request(`/api/v1/playerdata/profile?by=${encodeURIComponent(form.by)}&value=${encodeURIComponent(value)}`);
    await loadPlayerData();
  } catch (error) {
    ElMessage.error(error.message || "查询玩家失败");
  } finally {
    loading.value = false;
  }
}

async function loadPlayerData() {
  if (!profile.value?.uuid) return;
  const uuid = encodeURIComponent(profile.value.uuid);
  ordersLoading.value = true;
  try {
    const [identityData, orderData, bindingData] = await Promise.all([
      request(`/api/v1/playerdata/players/${uuid}/identities`),
      request(`/api/v1/playerdata/players/${uuid}/orders/raw-pending`),
      request(`/api/v1/player-bindings?player_uuid=${uuid}`),
    ]);
    identities.value = identityData?.identities || [];
    orders.value = orderData?.orders || [];
    binding.value = bindingData?.binding || null;
  } catch (error) {
    ElMessage.error(error.message || "加载玩家数据失败");
  } finally {
    ordersLoading.value = false;
  }
}

async function openBindingDialog() {
  bindingUserID.value = binding.value?.user_id || "";
  bindingDialogOpen.value = true;
  if (bindingUsers.value.length) return;
  try {
    const data = await request("/api/v1/users?page_size=100&status=active");
    bindingUsers.value = (data?.items || []).filter((item) => !item.player_binding || item.id === binding.value?.user_id);
  } catch (error) {
    ElMessage.error(error.message || "加载面板用户失败");
  }
}

async function savePlayerBinding() {
  if (!profile.value?.uuid || !bindingUserID.value || bindingSaving.value) return;
  bindingSaving.value = true;
  try {
    await request("/api/v1/player-bindings", {
      method: "PUT",
      body: JSON.stringify({ user_id: bindingUserID.value, player_uuid: profile.value.uuid }),
    });
    ElMessage.success("绑定已保存");
    bindingDialogOpen.value = false;
    await loadPlayerData();
  } catch (error) {
    ElMessage.error(error.message || "保存绑定失败");
  } finally {
    bindingSaving.value = false;
  }
}

async function unbindPlayer() {
  if (!profile.value?.uuid || bindingSaving.value) return;
  try {
    await ElMessageBox.confirm(`解除玩家 ${profile.value.name || profile.value.uuid} 的面板绑定？`, "解除绑定", {
      type: "warning", confirmButtonText: "解除", cancelButtonText: "取消",
    });
  } catch {
    return;
  }
  bindingSaving.value = true;
  try {
    await request(`/api/v1/player-bindings?player_uuid=${encodeURIComponent(profile.value.uuid)}`, { method: "DELETE" });
    ElMessage.success("已解除绑定");
    await loadPlayerData();
  } catch (error) {
    ElMessage.error(error.message || "解除绑定失败");
  } finally {
    bindingSaving.value = false;
  }
}

async function notifyShip(order) {
  if (!profile.value?.uuid || !order?.order_id || notifying.value) return;
  try {
    await ElMessageBox.confirm(
      `确认通知网易订单 ${order.order_id} 已发货？此操作只调用网易 Ship，不会发放本地仓库或货币。`,
      "通知网易已发货",
      { type: "warning", confirmButtonText: "确认通知", cancelButtonText: "取消" },
    );
  } catch (error) {
    if (error !== "cancel" && error !== "close") ElMessage.error(error.message || "操作已取消");
    return;
  }
  notifying.value = order.order_id;
  try {
    await request("/api/v1/playerdata/orders/notify-ship", {
      method: "POST",
      body: JSON.stringify({ uuid: profile.value.uuid, order_id: order.order_id }),
    });
    ElMessage.success("已通知网易服务器 Ship");
    await loadPlayerData();
  } catch (error) {
    ElMessage.error(error.message || "通知网易发货失败");
  } finally {
    notifying.value = "";
  }
}
</script>

<template>
  <div class="content-stack playerdata-page">
    <div class="page-toolbar">
      <div>
        <h2>玩家数据中心</h2>
        <p>查询 PlayerData 玩家资料、历史网易身份和网易原始未发货订单</p>
      </div>
      <el-tag type="success" effect="plain"><UserRound :size="13" /> PlayerData</el-tag>
    </div>

    <section class="playerdata-search data-section">
      <el-form inline @submit.prevent="searchPlayer">
        <el-form-item label="查询类型">
          <el-select v-model="form.by" style="width: 145px">
            <el-option v-for="item in lookupKinds" :key="item.value" :label="item.label" :value="item.value" />
          </el-select>
        </el-form-item>
        <el-form-item label="查询值">
          <el-input v-model="form.value" clearable placeholder="输入 UUID、UID、XUID 或游戏昵称" style="width: min(420px, 52vw)" @keyup.enter="searchPlayer" />
        </el-form-item>
        <el-form-item>
          <el-button type="primary" :loading="loading" @click="searchPlayer"><Search :size="15" /> 查询玩家</el-button>
        </el-form-item>
      </el-form>
      <el-alert title="当前 PlayerData 接口不支持按历史网易账户名反查玩家；查询到玩家后可以在身份页查看其全部网易身份。" type="info" :closable="false" show-icon />
    </section>

    <section v-if="profile" class="data-section" v-loading="loading || ordersLoading">
      <div class="section-title">
        <div><h3>{{ profile.name || "未命名玩家" }}</h3><p>玩家资料与网易商城管理</p></div>
        <el-button text :loading="ordersLoading" @click="loadPlayerData"><RefreshCw :size="15" />刷新</el-button>
      </div>
      <el-descriptions :column="3" border class="playerdata-profile">
        <el-descriptions-item label="UUID">{{ profile.uuid || "--" }}</el-descriptions-item>
        <el-descriptions-item label="UID">{{ profile.uid || "--" }}</el-descriptions-item>
        <el-descriptions-item label="XUID">{{ profile.xuid || "--" }}</el-descriptions-item>
      </el-descriptions>

      <div class="playerdata-binding">
        <div class="playerdata-binding-info">
          <Link2 :size="16" />
          <div>
            <span>绑定的面板用户</span>
            <strong v-if="binding">{{ binding.display_name || binding.username }}</strong>
            <strong v-else>未绑定</strong>
            <small v-if="binding">{{ binding.player_uuid }}</small>
          </div>
        </div>
        <div v-if="canBind" class="playerdata-binding-actions">
          <el-button size="small" @click="openBindingDialog">{{ binding ? "更换绑定" : "绑定面板用户" }}</el-button>
          <el-button v-if="binding" size="small" type="danger" plain :loading="bindingSaving" @click="unbindPlayer">解除绑定</el-button>
        </div>
      </div>

      <el-tabs v-model="activeTab" class="management-tabs">
        <el-tab-pane label="网易商城订单" name="orders">
          <div class="section-title playerdata-order-heading">
            <div><h3>原始未发货订单</h3><p>默认按购买时间倒序，保留网易原始 cmd 和订单 JSON。通知按钮只调用网易 Ship，不发放本地奖励。</p></div>
            <el-tag type="warning" effect="plain">{{ sortedOrders.length }} 条</el-tag>
          </div>
          <div v-if="!sortedOrders.length && !ordersLoading" class="empty-state"><strong>暂无未完成订单</strong></div>
          <div v-else class="table-frame">
            <el-table :data="sortedOrders" row-key="order_id" stripe>
              <el-table-column prop="order_id" label="网易订单号" min-width="175" show-overflow-tooltip />
              <el-table-column label="网易原始 cmd" min-width="220" show-overflow-tooltip><template #default="scope">{{ rawCommand(scope.row) }}</template></el-table-column>
              <el-table-column label="数量" width="90"><template #default="scope">{{ formatNumber(rawQuantity(scope.row)) }}</template></el-table-column>
              <el-table-column label="分组" min-width="110" show-overflow-tooltip><template #default="scope">{{ rawGroup(scope.row) }}</template></el-table-column>
              <el-table-column label="购买时间" min-width="170"><template #default="scope">{{ formatTime(scope.row.buy_time) }}</template></el-table-column>
              <el-table-column label="网易状态" width="110"><template #default="scope"><el-tag :type="isReceived(scope.row) ? 'success' : 'warning'" effect="plain">{{ isReceived(scope.row) ? "已发货" : "未发货" }}</el-tag></template></el-table-column>
              <el-table-column label="原始信息" min-width="360" show-overflow-tooltip><template #default="scope">{{ rawInfo(scope.row) }}</template></el-table-column>
              <el-table-column label="操作" width="180" fixed="right">
                <template #default="scope">
                  <el-button v-if="!isReceived(scope.row)" type="warning" size="small" :loading="notifying === scope.row.order_id" @click="notifyShip(scope.row)"><Send :size="14" />通知网易已发货</el-button>
                </template>
              </el-table-column>
            </el-table>
          </div>
        </el-tab-pane>
        <el-tab-pane label="网易身份" name="identities">
          <div v-if="!identities.length" class="empty-state"><strong>暂无历史网易身份</strong></div>
          <div v-else class="table-frame">
            <el-table :data="identities" row-key="netease_uuid" stripe>
              <el-table-column prop="netease_uuid" label="网易 UUID" min-width="300" show-overflow-tooltip />
              <el-table-column prop="platform" label="平台" width="120" />
              <el-table-column prop="nickname" label="网易昵称" min-width="180" />
            </el-table>
          </div>
        </el-tab-pane>
      </el-tabs>
    </section>

    <section v-else-if="!loading" class="empty-state"><UserRound :size="26" /><strong>请输入查询条件开始查询</strong></section>

    <el-dialog v-model="bindingDialogOpen" title="绑定面板用户" width="480px">
      <el-select v-model="bindingUserID" filterable placeholder="选择面板用户" style="width: 100%">
        <el-option
          v-for="user in bindingUsers"
          :key="user.id"
          :label="`${user.display_name}（${user.username}）`"
          :value="user.id"
        />
      </el-select>
      <p class="muted-text">一个玩家只能绑定一个面板用户；绑定后该用户可以作为工单负责人。</p>
      <template #footer>
        <el-button @click="bindingDialogOpen = false">取消</el-button>
        <el-button type="primary" :loading="bindingSaving" :disabled="!bindingUserID" @click="savePlayerBinding">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.playerdata-search { display: grid; gap: 8px; }
.playerdata-search :deep(.el-form) { display: flex; flex-wrap: wrap; align-items: flex-end; gap: 8px 12px; }
.playerdata-search :deep(.el-form-item) { margin-bottom: 0; }
.playerdata-profile { margin-bottom: 18px; }
.playerdata-binding { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin: 0 0 18px; padding: 12px 14px; border: 1px solid var(--app-border); background: var(--app-surface); }
.playerdata-binding-info { display: flex; align-items: center; gap: 10px; }
.playerdata-binding-info div { display: flex; flex-direction: column; gap: 2px; }
.playerdata-binding-info span { color: var(--app-text-muted); font-size: 12px; }
.playerdata-binding-info small { color: var(--app-text-muted); font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11px; }
.playerdata-binding-actions { display: flex; gap: 8px; }
.playerdata-order-heading { margin-bottom: 12px; }
.playerdata-order-heading p { max-width: 620px; }
</style>
