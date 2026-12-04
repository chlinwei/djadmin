export function isAgentClockAbnormal(clock) {
    return clock?.status === 'warning' || clock?.status === 'critical'
}

export function agentClockLabel(clock) {
    if (!clock) return '时钟未测'
    if (!isAgentClockAbnormal(clock)) return ''
    return `时钟${clock.offset_ms >= 0 ? '快' : '慢'} ${Math.round(Math.abs(clock.offset_ms) / 1000)} 秒`
}
