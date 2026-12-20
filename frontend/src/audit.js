// Shared labels for audit and alert surfaces (operation log page, overview
// banner, top bar alert drawer). Keep the action ids in sync with the backend
// `riskLevel` / `AuditAlertPolicy` definitions.
export const auditActionLabels = {
  "auth.login": "登录",
  "auth.login.frozen": "登录被冻结",
  "auth.login.cooldown": "登录进入冷却",
  "auth.login.blocked": "冻结期间尝试登录",
  "auth.login.throttled": "登录被限流",
  "auth.logout": "退出登录",
  "auth.password.change": "修改自己的密码",
  "system.initialize": "初始化超级管理员",
  "user.create": "创建用户",
  "user.update": "修改用户",
  "user.delete": "删除用户",
  "user.permission.update": "修改用户权限",
  "user.password.reset": "重置用户密码",
  "user.sessions.revoke": "强制用户下线",
  "user.login.unfreeze": "解除登录冻结",
  "user_group.create": "创建用户组",
  "user_group.update": "修改用户组",
  "user_group.delete": "删除用户组",
  "api_key.create": "创建 API Key",
  "api_key.rotate": "轮换 API Key",
  "api_key.revoke": "撤销 API Key",
  "console.command": "执行控制台命令",
  "console.subscribe": "打开控制台",
  "instance.start": "启动实例",
  "instance.stop": "停止实例",
  "instance.restart": "重启实例",
  "instance.kill": "强制停止实例",
  "instance.admins.update": "修改实例管理员",
  "deployment.start": "启动部署",
  "deployment.image_sync_back.start": "回传镜像",
  "node.create": "添加节点",
  "node.update": "修改节点",
  "node.delete": "删除节点",
  "server.create": "创建服务器",
  "server.update": "修改服务器",
  "server.delete": "删除服务器",
  "schedule.create": "创建定时任务",
  "schedule.update": "修改定时任务",
  "schedule.delete": "删除定时任务",
  "schedule.run": "手动运行定时任务",
  "mail.send": "发送邮件",
  "player.transfer": "跨服转移玩家",
  "player.binding.update": "修改玩家绑定",
  "player.binding.delete": "解除玩家绑定",
  "file.download": "下载文件",
  "file.delete": "删除文件",
  "file.write": "写入文件",
  "file.upload": "上传文件",
  "firewall.system.configure": "修改系统防火墙",
  "firewall.rule.create": "新增网络白名单",
  "firewall.rule.update": "修改网络白名单",
  "firewall.rule.delete": "删除网络白名单",
  "operator.add": "添加 OP",
  "operator.delete": "移除 OP",
  "operator.activate": "同步 OP",
  "plugin.upload": "上传插件",
  "plugin.upload.instance": "上传插件到子服",
  "plugin.enable": "启用插件",
  "plugin.disable": "禁用插件",
  "plugin.uninstall": "卸载插件",
  "plugin.remove": "移除插件",
  "plugin.deploy": "部署插件",
  "plugin.deploy.preferences": "修改插件部署偏好",
  "plugin.rescan": "重新扫描插件",
  "plugin.auto_install": "自动安装插件",
  "proxy.sync.configure": "配置代理同步",
  "proxy.sync.target.configure": "配置代理同步目标",
  "resourcepacks.build.start": "构建资源包",
  "winapp.release.publish": "发布客户端更新",
  "net_games.account.verify": "验证网易账号",
  "net_games.account.delete": "删除网易账号",
  "net_games.settings.update": "修改网易采集设置",
  "net_games.collect": "手动采集网络游戏",
  "net_games.preference.update": "修改网络游戏偏好",
  "alert.acknowledge": "确认告警",
  "api.mutation": "未分类操作",
};

export function auditActionLabel(action) {
  return auditActionLabels[action] || action;
}

export function alertLabel(row) {
  if (!row.alert) return "";
  return row.alert_severity === "critical" ? "严重" : "警告";
}

export function criticalAlerts(items, total) {
  const rows = items ?? [];
  const critical = rows.filter((row) => row.severity === "critical");
  // A mixed page from an older server includes warnings in its total.
  return { items: critical, total: critical.length === rows.length ? total ?? critical.length : critical.length };
}

export const riskLabels = { normal: "普通", high: "高风险", critical: "严重" };
export const riskTypes = { normal: "info", high: "warning", critical: "danger" };
export const authLabels = { password: "面板", api_key: "API KEY", anonymous: "匿名" };
export const clientLabels = { web: "浏览器", winapp: "Windows 客户端", api: "API" };
