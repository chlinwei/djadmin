<template>
    <div class="time-range-chart-plot">
        <div
            ref="canvas"
            class="time-range-chart-canvas"
            :class="{ 'can-select': timeWindow && !loading }"
            @pointerdown="startSelection"
            @pointermove="moveSelection"
            @pointerup="finishSelection"
            @pointercancel="cancelSelection"
            @lostpointercapture="cancelSelection"
        ></div>
        <div v-if="selectionStyle" class="time-range-chart-selection" :style="selectionStyle" aria-hidden="true"></div>
    </div>
</template>

<script setup>
import { ref, watch } from 'vue'

const props = defineProps({
    getChart: { type: Function, required: true },
    grid: { type: Object, required: true },
    timeWindow: Array,
    loading: Boolean,
})
const emit = defineEmits(['select-range'])
const canvas = ref(null)
const selectionStyle = ref(null)
let drag = null

function startSelection(event) {
    if (drag || event.pointerType !== 'mouse' || event.button !== 0 || !props.timeWindow || props.loading) return
    const chart = props.getChart()
    if (!chart) return
    const plot = canvas.value
    const { left, top } = plot.getBoundingClientRect()
    const originX = left + plot.clientLeft
    const point = [event.clientX - originX, event.clientY - top - plot.clientTop]
    if (!chart.containPixel({ gridIndex: 0 }, point)) return

    const [start, end] = props.timeWindow
    const axis = { xAxisIndex: 0 }
    const minX = chart.convertToPixel(axis, start)
    const maxX = chart.convertToPixel(axis, end)
    if (!Number.isFinite(maxX - minX) || maxX <= minX || end <= start) return
    drag = { pointerId: event.pointerId, originX, x: point[0], minX, maxX, start, end }
    plot.setPointerCapture(event.pointerId)
}

function getSelection(event) {
    const x = Math.max(drag.minX, Math.min(drag.maxX, event.clientX - drag.originX))
    if (Math.abs(x - drag.x) < 4) return null
    return [Math.min(drag.x, x), Math.max(drag.x, x)]
}

function moveSelection(event) {
    if (event.pointerId !== drag?.pointerId) return
    const selection = getSelection(event)
    const plot = canvas.value
    selectionStyle.value = selection ? {
        left: `${plot.clientLeft + selection[0]}px`,
        width: `${selection[1] - selection[0]}px`,
        top: `${plot.clientTop + props.grid.top}px`,
        height: `${plot.clientHeight - props.grid.top - props.grid.bottom}px`,
    } : null
}

function finishSelection(event) {
    if (event.pointerId !== drag?.pointerId) return
    const selection = getSelection(event)
    const { start, end, minX, maxX } = drag
    clearSelection()
    if (!selection || props.loading) return

    const range = selection.map((x) => Math.round(start + (x - minX) / (maxX - minX) * (end - start)))
    if (range[0] < range[1] && (range[0] !== start || range[1] !== end)) emit('select-range', range)
}

function clearSelection() {
    drag = null
    selectionStyle.value = null
}

function cancelSelection(event) {
    if (event.pointerId === drag?.pointerId) clearSelection()
}

watch([() => props.timeWindow, () => props.loading], clearSelection)
defineExpose({ canvas, clearSelection })
</script>

<style scoped>
.time-range-chart-plot {
    min-width: 0;
    min-height: 0;
    position: relative;
}

.time-range-chart-canvas {
    position: absolute;
    inset: 0;
}

.time-range-chart-canvas.can-select {
    cursor: crosshair;
    user-select: none;
}

.time-range-chart-selection {
    position: absolute;
    box-sizing: border-box;
    background: rgb(84 112 198 / 18%);
    border-inline: 1px solid rgb(84 112 198 / 45%);
    pointer-events: none;
}
</style>
