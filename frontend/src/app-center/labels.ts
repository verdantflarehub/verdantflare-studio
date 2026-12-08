export const actionLabels: Record<string, string> = { detail: '查看', refresh: '刷新', open: '打开', install: '安装', upgrade: '更新', start: '启动', stop: '停止', restart: '重启', delete: '移除', progress: '查看进度', force_upgrade: '强制升级…' }
export const statusLabels: Record<string, string> = {
  READY: '运行中', STOPPED: '已停止', STARTING: '处理中', STOPPING: '处理中', DEGRADED: '异常', SERVICE_ABSENT: '异常',
  NOT_INSTALLED: '未安装', INSTALLATION_PENDING: '处理中', INSTALLATION_FAILED: '异常', INSTALLATION_REMOVED: '未安装',
  STATE_UNKNOWN: '状态待确认', BINDING_CONFLICT: '异常', OBSERVED_DEPLOYMENT: '异常', OPERATION_IN_PROGRESS: '处理中', RECOVERY_REQUIRED: '异常',
}
export const displayStatusLabel = (statusCode: string, lastKnown?: string) => {
  if (statusCode === 'STATE_UNKNOWN') return lastKnown || statusLabels.STATE_UNKNOWN
  return statusLabels[statusCode] ?? '状态待确认'
}
export const reasonLabels: Record<string, string> = {
  LEGACY_WORKSPACE_GONE: '应用连接已释放，请重新打开。', LEGACY_WORKSPACE_LIMIT: '当前应用连接过多，请关闭闲置页面后重试。',
  INVALID_LEGACY_RESPONSE: '应用内容读取不完整或无法校验，请重新连接。', STUDIO_SESSION_CHANGED: '登录状态已变化，请重新打开应用。',
  APPCENTER_LEGACY_RECOVERY_INVALID: '旧操作记录无法校验，原记录已保留。请检查原操作后恢复。',
  APPCENTER_LEGACY_STORAGE_UNAVAILABLE: '暂时无法读取旧操作记录，新提交已暂停。',
  APPCENTER_LEGACY_CONFLICT: '旧操作记录发生冲突，原记录已保留，请刷新后检查。',
  APPCENTER_OPERATION_UNAVAILABLE: '暂时无法读取操作进度，请稍后刷新。',
  APPCENTER_INVALID_OPERATION: '操作响应与当前应用不一致，请刷新后检查。',
  SERVICE_UNAVAILABLE: '服务暂时不可用，请检查应用状态后重试。', INTERNAL: '操作发生错误，请检查应用状态。',
  APPCENTER_RECOVERY_STORAGE_UNAVAILABLE: '恢复存储不可用，新的提交已暂停。请检查存储并确认已有操作状态。',
  APPCENTER_RECOVERY_SCOPE_CHANGED: '登录状态已变化，请重新登录后检查原操作。',
  APPCENTER_RECOVERY_LIMIT: '待确认操作过多，请先恢复已有操作。',
  APPCENTER_RECOVERY_PENDING: '此应用已有待确认请求，请先恢复原请求。',
  APPCENTER_SUBMISSION_UNKNOWN: '尚无法确认提交结果，请恢复原请求。',
  CONFLICT: '请求与已有操作冲突，请检查原操作和应用状态。', RELEASE_UNVERIFIED: '此版本尚未完成发行校验。',
  FORCE_BASIS_STALE: '引用的失败操作已不是最近一次、版本已变或已被另一次强制升级使用，请刷新后重新判断。',
  INVALID_LEGACY_ROUTE: '旧入口地址无效，请从应用中心重新打开', LEGACY_ENTRY_AMBIGUOUS: '无法唯一确定此入口对应的应用，请从卡片打开',
  LEGACY_BACKEND_CHANGED: '应用部署或入口配置已变化，请刷新后重试', APPCENTER_INVALID_OPEN: '应用入口响应无法校验，请重试',
  LEGACY_ENTRY_UNMAPPED: '此应用入口已不可用，请从应用中心重新打开',
  INSTANCE_NOT_FOUND: '此实例不存在或当前账号无权访问，请返回应用中心选择实例',
  INSTANCE_UNAVAILABLE: '此实例当前不可打开，请返回应用中心查看实例状态',
  ENTRY_UNVERIFIED: '入口资料尚未完成校验', HOST_UNSUPPORTED: '当前客户端不支持此入口',
  APPCENTER_BINDING_CHANGED: '应用状态或入口已变化，请刷新后重新打开', APPCENTER_OPEN_UNAVAILABLE: '此应用当前不可打开',
  ACTION_UNSUPPORTED: '此操作暂不可用', PERMISSION_DENIED: '当前账号没有权限', OPERATION_IN_PROGRESS: '请等待当前操作结束',
  BINDING_CONFLICT: '安装信息发生冲突，请刷新后检查', FACTS_UNAVAILABLE: '无法确认当前状态，请刷新',
  SERVICE_NOT_READY: '应用服务尚未就绪', ENTRY_UNAVAILABLE: '入口暂不可用', ENTRY_UNREGISTERED: '尚无可用入口',
  INSTALLATION_NOT_CONFIRMED: '安装尚未确认', INSTALLATION_STATE_CONFLICT: '安装状态已变化，请刷新',
  HOST_INCOMPATIBLE: '当前客户端不支持此入口', UNAUTHENTICATED: '请重新登录',
  APPCENTER_DEPENDENCY_UNAVAILABLE: '应用信息暂时无法加载，请稍后重试', APPCENTER_PROTOCOL_UNSUPPORTED: '服务正在更新，请稍后重试',
  APPCENTER_INVALID_VIEW: '应用信息暂时无法校验，请重试', APPCENTER_INVALID_FACTS: '应用信息暂时无法校验，请重试',
}
export const reasonLabel = (code: string | null) => code ? reasonLabels[code] ?? '当前暂不可用，请稍后重试' : ''
const factLabels: Record<string, string> = {
  pending: '待确认', installed: '已安装', failed: '失败', removed: '已移除', ready: '已就绪', stopped: '已停止', starting: '启动中', stopping: '停止中', degraded: '服务异常', absent: '未部署', unknown: '未知',
  available: '可用', unavailable: '暂不可用', denied: '无访问权限', incompatible: '客户端不兼容', accepted: '已受理', running: '进行中', succeeded: '已完成', completed: '已结束', recovery_required: '需要恢复',
  checking: '检查中', downloading: '下载中', verifying: '校验中', installing: '安装中', warming: '准备中', deleting: '移除中', sealing: '保护当前工作', applying: '应用更新', publishing: '确认版本', releasing: '恢复服务', restoring: '恢复原版本',
}
export const factLabel = (code: string | null | undefined) => code ? factLabels[code] ?? '状态待确认' : '暂无'
