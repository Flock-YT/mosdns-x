<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { init, use, graphic, type ECharts } from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import { LineChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, MarkPointComponent, MarkLineComponent } from 'echarts/components'
import type { Point } from '../api'
import { date, num, span, time } from '../format'
import { dark } from '../theme'
import { setCustom, interval } from '../state'

use([CanvasRenderer, LineChart, GridComponent, TooltipComponent, MarkPointComponent, MarkLineComponent])

const props = defineProps<{ data: Point[]; kind: 'total' | 'rejected' | 'failed'; hero?: boolean }>()
const root = ref<HTMLDivElement>()
const names = { total: '查询', rejected: '拒绝', failed: '解析失败' }
const peak = computed(() => props.data.reduce((a,b) => (!a || a[props.kind] < b[props.kind]) ? b : a, props.data[0]))
let chart: ECharts | undefined
let observer: ResizeObserver | undefined
const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
function bound(i: number) {
  return [Math.max(interval.value.from, props.data[i].time), Math.min(interval.value.to, props.data[i+1]?.time || interval.value.to)] as const
}
function draw() {
  if (!chart) return
  const {data,kind,hero} = props
  const compact = chart.getWidth() < 520
  const up = hero ? '#7fffe0' : kind === 'total' ? (dark.value?'#879cff':'#4c68f6') : (dark.value?'#ffad86':'#e77838')
  const fg = hero ? '#c4d6fa' : dark.value?'#a5b5d0':'#63738e'
  const maxIndex = data.indexOf(peak.value)
  const range = interval.value.to - interval.value.from
  const labels = data.map(p => range > 86400 ? date(p.time) : time(p.time))
  const marker = peak.value && peak.value[kind] && hero ? {
    symbol: 'circle', symbolSize: 10,
    itemStyle: {color:'#e9fff9',borderColor:'#3ae2bb', borderWidth:3,shadowBlur:12,shadowColor:'#5dffd8'},
    label: {
      show:true,position:'top',distance:12, color:'#bcfff1', fontWeight:560, fontSize:12,
      backgroundColor:'#133555',borderColor:'#478886',borderWidth:1,padding:[7,10],borderRadius:8,
      align:maxIndex > .7*data.length?'right':maxIndex < .3*data.length?'left':'center',
      formatter: (range > 86400 ? date(peak.value.time)+' ' : '')+time(peak.value.time)+' · '+num(peak.value[kind])+' 次',
    },
    data:[{coord:[maxIndex,peak.value[kind]]}],
  } : undefined
  chart.setOption({
    animation:!reduced,animationDuration:420,animationDurationUpdate:270,
    grid:{left:4,right:22,top:hero ? 50 : 14,bottom:0,containLabel:true},
    tooltip:{
      trigger:'axis',confine:true,renderMode:'richText',backgroundColor:'#101f3a',borderColor:'#496087',borderWidth:1,
      textStyle:{fontSize:12,color:'#fff',lineHeight:19},padding:10,
      axisPointer:{type:'line',lineStyle:{color:up,opacity:.7,type:'dashed'}},
      formatter:(points:{dataIndex:number}[])=>{
        const i=points[0].dataIndex
        return span(...bound(i))+'\n'+names[kind]+'　'+num(data[i][kind])+' 次'
      },
    },
    xAxis:{type:'category',data:labels,boundaryGap:false,axisLine:{show:false},axisTick:{show:false},
      axisLabel:{color:fg,fontSize:11,margin:13,hideOverlap:true,showMaxLabel:true,
        interval:Math.max(0,Math.ceil(data.length/(compact?4:7))-1),
        formatter: (label:string,index:number)=>range>86400&&range<=86400*7 ? label+' '+time(data[index].time) : label}},
    yAxis:{type:'value',minInterval:1,splitNumber:3,axisLabel:{color:fg,fontSize:11,formatter:(v:number)=>v>=1e6?v/1e6+'m':v>=1000?v/1000+'k':v},
      splitLine:{lineStyle:{type:'dashed',color:hero?'#9cc6ff36':dark.value?'#354258':'#e1e8f4'}}},
    series:[{
      type:'line',smooth:0.24,clip:false,showSymbol:data.length===1,symbol:'circle',symbolSize:6,
      data:data.map(d=>d[kind]),itemStyle:{color:up},
      lineStyle:{width:2.7,color:hero?new graphic.LinearGradient(0,0,0,1,[{offset:0,color:up},{offset:1,color:'#77b3ff'}]):up},
      areaStyle:{color:new graphic.LinearGradient(0,0,0,1,[{offset:0,color:up+'80'},{offset:.9,color:hero?'#41b9f921':up+'13'},{offset:1,color:up+'04'}])},
      markPoint:marker,markLine:marker?{silent:true,symbol:'none',label:{show:false},lineStyle:{color:up,type:'dashed',opacity:.45},data:[{xAxis:maxIndex}]}:undefined
    }],
  },{notMerge:true,lazyUpdate:false})
}
onMounted(()=>{
  chart=init(root.value!)
  observer=new ResizeObserver(()=>{chart?.resize();draw()})
  observer.observe(root.value!)
  chart.getZr().on('click',e=>{
    const xy=[e.offsetX,e.offsetY]
    if(!chart?.containPixel('grid',xy)) return
    const i=chart.convertFromPixel({seriesIndex:0},xy)[0]
    if(props.data[i]) setCustom(...bound(i),true)
  })
  draw()
})
watch([()=>props.data,()=>props.kind,dark],([a,k,d],[b,old,theme])=>{
  if (k===old && d===theme && a.length===b.length && a.every((v,i)=>v.time===b[i].time && v[k]===b[i][k])) return
  draw()
})
onBeforeUnmount(()=>{observer?.disconnect();chart?.dispose();chart=undefined})
</script>
<template>
  <div ref="root" class="trend" role="img" :aria-label="names[kind]+'趋势，峰值 '+num(peak?.[kind] || 0)+' 次'"></div>
</template>
<style scoped>
.trend {width:100%;height:212px;min-width:0;cursor:crosshair;overflow:hidden}
@media(max-width:740px){.trend{height:180px}}
</style>
