export type TrafficSample = { up:number; down:number };
// One retained sample with a stable position. The chart's x domain slides
// over these sequence numbers, so retained samples glide left and new ones
// enter from the right instead of morphing unrelated array positions.
export type TrafficRow = TrafficSample & { seq:number };

// Mirrors the engine's ring buffer (`bars = 72`): the plot always holds the
// latest 72-sample window. Keeping the span fixed from the first sample means
// the x axis never rescales while the history grows.
export const TRAFFIC_WINDOW = 72;
// Subdivisions per sample for the monotone cubic curve. Dense enough that
// straight segments between the resampled points read as a smooth curve at
// both overview sizes, while every point stays inside the recorded range.
export const TRAFFIC_CURVE_STEPS = 8;

const peak = (history:TrafficSample[]) => Math.max(0,...history.map(v=>Math.max(v.up,v.down)));

// A little headroom and hysteresis keep a quiet chart from breathing every second.
export function trafficScale(history:TrafficSample[], current=1024):number {
  const desired=Math.max(1024,2**Math.ceil(Math.log2(Math.max(1,peak(history)*1.18))));
  return desired>current||desired*2<current?desired:current;
}

const clean = (v:TrafficSample):TrafficSample => ({
  up: Math.max(0, Number.isFinite(v.up) ? v.up : 0),
  down: Math.max(0, Number.isFinite(v.down) ? v.down : 0),
});

// Match retained samples by value overlap, exactly like a sliding window:
// samples the next history still contains keep their sequence numbers, only
// the genuinely new tail gets fresh ones. No overlap means the history was
// reset or a gap was skipped, and the caller snaps instead of animating.
export function trafficSeries(previous:TrafficRow[], next:TrafficSample[]):{rows:TrafficRow[]; continuous:boolean} {
  const samples = next.map(clean);
  if(!samples.length) return {rows:[], continuous:false};
  if(!previous.length) return {rows:samples.map((v,index)=>({...v,seq:index})), continuous:false};
  let overlap = Math.min(previous.length, samples.length);
  for(; overlap>0; overlap--){
    if(samples.slice(0,overlap).every((v,i)=>{ const kept=previous[previous.length-overlap+i]; return v.up===kept.up&&v.down===kept.down; })) break;
  }
  const keptSeqs = previous.slice(previous.length-overlap).map(v=>v.seq);
  let seq = previous[previous.length-1].seq+1;
  const rows = samples.map((v,index)=> index<overlap ? {...v,seq:keptSeqs[index]} : {...v,seq:seq++});
  return {rows, continuous:overlap>0};
}

// A fixed-width window ending just past the newest sample ("now" at the
// right edge). A half-step at both ends keeps the first and newest points
// (and the newest sample's dot) off the plot edges, while the constant span
// keeps sample spacing stable instead of rescaling as the history grows.
export function trafficDomain(rows:TrafficRow[]):[number,number] {
  const end = (rows.length ? rows[rows.length-1].seq : 0) + 0.5;
  return [end - TRAFFIC_WINDOW, end];
}

type Channel = 'down' | 'up';

// Monotone cubic (Fritsch-Carlson) interpolation of one channel: zero
// tangents at local extrema and a harmonic mean between neighbours of the
// same sign. The curve never overshoots its recorded segment, so it cannot
// invent load or dip below zero beside an isolated spike (which the official
// natural spline does between flat samples after a spike).
function smoothChannel(rows:TrafficRow[], key:Channel, steps:number):{seq:number; value:number}[] {
  const out:{seq:number; value:number}[] = [];
  if(rows.length<=1) return rows.map(row=>({seq:row.seq,value:row[key]}));
  const n = rows.length;
  const slopes:number[] = new Array(n-1);
  for(let i=0;i<n-1;i++){
    const dx = rows[i+1].seq - rows[i].seq;
    slopes[i] = dx>0 ? (rows[i+1][key]-rows[i][key])/dx : 0;
  }
  const tangents:number[] = new Array(n);
  tangents[0] = slopes[0] ?? 0;
  tangents[n-1] = slopes[n-2] ?? 0;
  for(let i=1;i<n-1;i++){
    const a = slopes[i-1], b = slopes[i];
    tangents[i] = a*b>0 ? 2*a*b/(a+b) : 0;
  }
  for(let i=0;i<n-1;i++){
    const a = rows[i], b = rows[i+1];
    const dx = b.seq - a.seq;
    const ya = a[key], yb = b[key], ma = tangents[i], mb = tangents[i+1];
    const lo = Math.min(ya,yb), hi = Math.max(ya,yb);
    out.push({seq:a.seq,value:ya});
    if(!(dx>0)) continue;
    for(let j=1;j<steps;j++){
      const t = j/steps, t2 = t*t, t3 = t2*t;
      const y = (2*t3-3*t2+1)*ya + (t3-2*t2+t)*dx*ma + (-2*t3+3*t2)*yb + (t3-t2)*dx*mb;
      out.push({seq:a.seq+dx*t,value:Math.min(hi,Math.max(lo,y))});
    }
  }
  out.push({seq:rows[n-1].seq,value:rows[n-1][key]});
  return out;
}

// Rows for the official Line/Area marks: the recorded samples plus monotone
// cubic points between them. The hover inspector still reads the original
// rows, so readings stay on real samples; the dense marks only draw the
// smooth curve.
export function trafficSmooth(rows:TrafficRow[], steps=TRAFFIC_CURVE_STEPS):TrafficRow[] {
  if(rows.length<=1) return rows;
  const count = steps<1 ? 1 : Math.floor(steps);
  const down = smoothChannel(rows,'down',count);
  const up = smoothChannel(rows,'up',count);
  return down.map((point,index)=>({seq:point.seq,down:point.value,up:up[index]?.value ?? 0}));
}
