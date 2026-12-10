export type TrafficSample = { up:number; down:number };
// One retained sample with a stable position. The chart's x domain slides
// over these sequence numbers, so retained samples glide left and new ones
// enter from the right instead of morphing unrelated array positions.
export type TrafficRow = TrafficSample & { seq:number };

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

// A half-step at both ends keeps the first and newest points (and the newest
// sample's dot) off the plot edges.
export function trafficDomain(rows:TrafficRow[]):[number,number] {
  return rows.length ? [rows[0].seq-0.5, rows[rows.length-1].seq+0.5] : [0,1];
}
