<script setup>
import { computed, reactive, ref } from "vue";
import { ElMessage } from "element-plus";
import { Mail, Plus, Send, Trash2 } from "lucide-vue-next";
import { request } from "../api";
import { sessionState } from "../session";

const submitting = ref(false);
const formRef = ref();
const defaultExpiry = () => new Date(Date.now() + 30 * 24 * 60 * 60 * 1000);
const form = reactive({
  type: "system",
  audience: "all",
  senderUUID: "",
  recipients: "",
  title: "",
  body: "",
  expiresAt: defaultExpiry(),
  attachments: [],
});
const enabled = computed(() => Boolean(sessionState.features?.mail));
const rules = {
  title: [{ required: true, message: "请输入邮件标题", trigger: "blur" }],
  body: [{ required: true, message: "请输入邮件正文", trigger: "blur" }],
  senderUUID: [{ required: true, message: "管理员邮件需要发送者 UUID", trigger: "blur" }],
  expiresAt: [{ required: true, message: "群发邮件需要设置过期时间", trigger: "change" }],
};

function addAttachment() {
  if (form.attachments.length >= 16) {
    ElMessage.warning("最多只能添加 16 个附件");
    return;
  }
  form.attachments.push({ kind: "item", itemKey: "", itemAmount: 1, currencyID: "", currencyAmount: 1, command: "" });
}

function removeAttachment(index) {
  form.attachments.splice(index, 1);
}

function onTypeChange() {
  if (form.type !== "system") {
    const before = form.attachments.length;
    form.attachments = form.attachments.filter((attachment) => attachment.kind !== "command");
    if (form.attachments.length !== before) {
      ElMessage.info("命令附件仅系统邮件可用，已移除");
    }
  }
}

function onAudienceChange() {
  if (form.audience !== "explicit") {
    form.recipients = "";
    if (!form.expiresAt || new Date(form.expiresAt).getTime() <= Date.now()) {
      form.expiresAt = defaultExpiry();
    }
  }
}

function disablePastDate(value) {
  const start = new Date();
  start.setHours(0, 0, 0, 0);
  return value.getTime() < start.getTime();
}

function buildAttachments() {
  return form.attachments.map((attachment) => {
    if (attachment.kind === "currency") {
      return { kind: "currency", currency_id: attachment.currencyID.trim(), currency_amount: Number(attachment.currencyAmount) };
    }
    if (attachment.kind === "command") {
      return { kind: "command", command: attachment.command.trim() };
    }
    return { kind: "item", item_key: attachment.itemKey.trim(), item_amount: Number(attachment.itemAmount) };
  });
}

async function submit() {
  if (!enabled.value || submitting.value) return;
  const valid = await formRef.value?.validate().catch(() => false);
  if (!valid) return;
  const recipients = form.recipients.split(/\r?\n|,/).map((value) => value.trim()).filter(Boolean);
  if (form.audience === "explicit" && !recipients.length) {
    ElMessage.error("请填写至少一个收件人 UUID");
    return;
  }
  if (form.audience !== "explicit" && !form.expiresAt) {
    ElMessage.error("请设置群发邮件的过期时间");
    return;
  }
  const attachments = buildAttachments();
  if (form.type !== "system" && attachments.some((item) => item.kind === "command")) {
    ElMessage.error("命令附件仅系统邮件可用");
    return;
  }
  submitting.value = true;
  try {
    const body = {
      type: form.type,
      audience: form.audience,
      sender_uuid: form.type === "admin" ? form.senderUUID.trim() : undefined,
      recipients: form.audience === "explicit" ? recipients : undefined,
      expires_at: form.audience === "explicit" ? undefined : new Date(form.expiresAt).toISOString(),
      title: form.title.trim(),
      body: form.body,
      attachments: attachments.length ? attachments : undefined,
    };
    await request("/api/v1/mail/send", { method: "POST", body: JSON.stringify(body) });
    ElMessage.success("邮件已发送");
    Object.assign(form, {
      type: "system",
      audience: "all",
      senderUUID: "",
      recipients: "",
      title: "",
      body: "",
      expiresAt: defaultExpiry(),
      attachments: [],
    });
    formRef.value?.clearValidate();
  } catch (error) {
    ElMessage.error(error.message || "邮件发送失败");
  } finally {
    submitting.value = false;
  }
}
</script>

<template>
  <div class="content-stack">
    <div class="page-toolbar">
      <div><h2>发送邮件</h2><p>通过 PlayerData 向玩家投递系统或管理员邮件</p></div>
      <el-tag v-if="enabled" type="success" effect="plain"><Mail :size="13" /> 已启用</el-tag>
      <el-tag v-else type="info" effect="plain">功能未启用</el-tag>
    </div>

    <section v-if="enabled" class="mail-compose">
      <el-form ref="formRef" :model="form" :rules="rules" label-position="top" @submit.prevent="submit">
        <div class="mail-grid">
          <el-form-item label="邮件类型">
            <el-radio-group v-model="form.type" @change="onTypeChange">
              <el-radio-button label="system">系统邮件</el-radio-button>
              <el-radio-button label="admin">管理员邮件</el-radio-button>
            </el-radio-group>
          </el-form-item>
          <el-form-item label="发送范围">
            <el-select v-model="form.audience" class="mail-select" @change="onAudienceChange">
              <el-option label="全服玩家（有效期内新上线也会收到）" value="all" />
              <el-option label="当前在线玩家" value="online" />
              <el-option label="指定玩家" value="explicit" />
            </el-select>
          </el-form-item>
        </div>
        <el-form-item v-if="form.type === 'admin'" label="发送者 UUID" prop="senderUUID">
          <el-input v-model="form.senderUUID" placeholder="PlayerData 中的玩家 UUID" />
        </el-form-item>
        <el-form-item v-if="form.audience === 'explicit'" label="收件人 UUID" required>
          <el-input v-model="form.recipients" type="textarea" :rows="3" placeholder="每行一个 UUID，也可用逗号分隔" />
        </el-form-item>
        <el-form-item v-else label="过期时间" prop="expiresAt">
          <el-date-picker
            v-model="form.expiresAt"
            type="datetime"
            class="mail-date"
            placeholder="过期后不再向新上线玩家投递"
            :disabled-date="disablePastDate"
          />
        </el-form-item>
        <el-form-item label="标题" prop="title"><el-input v-model="form.title" maxlength="128" show-word-limit /></el-form-item>
        <el-form-item label="正文" prop="body">
          <el-input v-model="form.body" type="textarea" :rows="8" maxlength="8192" show-word-limit />
          <span class="mail-hint">超过 2048 字会自动分页，最多 32 页。</span>
        </el-form-item>
        <div class="mail-attachments">
          <div class="mail-section-heading">
            <strong>附件</strong>
            <span class="mail-hint">最多 16 个；命令附件仅系统邮件可用</span>
            <el-button text type="primary" @click="addAttachment"><Plus :size="15" /> 添加附件</el-button>
          </div>
          <div v-for="(attachment, index) in form.attachments" :key="index" class="mail-attachment-row">
            <el-select v-model="attachment.kind" class="mail-attachment-kind">
              <el-option label="物品" value="item" />
              <el-option label="货币" value="currency" />
              <el-option v-if="form.type === 'system'" label="命令" value="command" />
            </el-select>
            <template v-if="attachment.kind === 'item'">
              <el-input v-model="attachment.itemKey" class="mail-attachment-field" placeholder="item_key" />
              <el-input-number v-model="attachment.itemAmount" :min="1" :max="2147483647" />
            </template>
            <template v-else-if="attachment.kind === 'currency'">
              <el-input v-model="attachment.currencyID" class="mail-attachment-field" placeholder="currency_id" />
              <el-input-number v-model="attachment.currencyAmount" :min="1" :max="2147483647" />
            </template>
            <template v-else>
              <el-input v-model="attachment.command" class="mail-attachment-field" placeholder="命令（不含前导 /）" />
            </template>
            <el-button text type="danger" aria-label="删除附件" @click="removeAttachment(index)"><Trash2 :size="16" /></el-button>
          </div>
          <span v-if="!form.attachments.length" class="mail-muted">无附件</span>
        </div>
        <div class="mail-actions"><el-button type="primary" :loading="submitting" @click="submit"><Send :size="15" />发送邮件</el-button></div>
      </el-form>
    </section>
    <section v-else class="empty-resource"><Mail :size="26" /><strong>邮件功能未启用</strong><span>请在面板配置中启用 features.mail 并配置 PlayerData。</span></section>
  </div>
</template>

<style scoped>
.mail-compose { max-width: 860px; border: 1px solid var(--app-border); padding: 22px; background: var(--app-surface); }
.mail-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 18px; }
.mail-section-heading, .mail-actions { display: flex; align-items: center; justify-content: space-between; }
.mail-section-heading { gap: 12px; }
.mail-attachments { margin-top: 8px; border-top: 1px solid var(--app-border); padding-top: 14px; }
.mail-attachment-row { display: flex; align-items: center; gap: 8px; margin-top: 8px; }
.mail-attachment-kind { width: 104px; flex: none; }
.mail-attachment-field { flex: 1; min-width: 0; }
.mail-select, .mail-date { width: 100%; }
.mail-hint { color: var(--app-text-muted); font-size: 12px; }
.mail-muted { display: block; margin-top: 8px; color: var(--app-text-muted); font-size: 13px; }
.mail-actions { justify-content: flex-end; margin-top: 22px; }
@media (max-width: 700px) { .mail-compose { padding: 16px; } .mail-grid { grid-template-columns: 1fr; gap: 0; } }
</style>
