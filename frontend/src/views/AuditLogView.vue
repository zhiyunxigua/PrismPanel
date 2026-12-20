<script setup>
import AuditPanel from "../components/users/AuditPanel.vue";
import { hasPermission } from "../session";
</script>

<template>
  <div class="content-stack">
    <div class="page-toolbar">
      <div>
        <h2>用户日志</h2>
        <p>所有人的面板 / API KEY 操作记录，标注告警等级，可按动作、风险、来源筛选</p>
      </div>
      <el-tag v-if="hasPermission('alert.acknowledge')" type="info" effect="plain" size="small">
        警告无需确认，严重告警可在总览或顶部铃铛中确认
      </el-tag>
    </div>
    <AuditPanel />
  </div>
</template>
