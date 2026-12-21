import { expect, test } from 'nsh/test';
import { TRAFFIC_WINDOW, trafficDomain, trafficScale, trafficSeries, trafficSmooth } from './traffic';
const samples=(...values:number[])=>values.map(down=>({down,up:down/4}));
const series=(...values:number[])=>trafficSeries([],samples(...values)).rows;

test('rolling traffic keeps retained samples on their sequence numbers',()=>{
  const next=samples(300,200,400);
  const {rows,continuous}=trafficSeries(series(100,300,200),next);
  expect(continuous).toBe(true);
  expect(rows).toEqual(next.map((v,index)=>({...v,seq:index+1})));
  expect(trafficDomain(rows)).toEqual([3.5-TRAFFIC_WINDOW,3.5]);
});

test('traffic handles growing histories and skipped snapshots',()=>{
  const grown=trafficSeries(series(100,300,200),samples(100,300,200,400));
  expect(grown.continuous).toBe(true);
  expect(grown.rows.map(r=>r.seq)).toEqual([0,1,2,3]);
  const skipped=trafficSeries(series(100,300,200),samples(200,400,500));
  expect(skipped.continuous).toBe(true);
  expect(skipped.rows.map(r=>r.seq)).toEqual([2,3,4]);
  expect(skipped.rows.map(r=>({down:r.down,up:r.up}))).toEqual(samples(200,400,500));
});

test('an interrupted slide continues from the last retained sequence',()=>{
  const second=trafficSeries(series(100,300,200),samples(300,200,400)).rows;
  const third=trafficSeries(second,samples(200,400,500));
  expect(third.continuous).toBe(true);
  expect(third.rows.map(r=>r.seq)).toEqual([2,3,4]);
});

test('a reset history is discontinuous and snaps with fresh sequence numbers',()=>{
  const reset=trafficSeries(series(100,300,200),samples(700,800,900));
  expect(reset.continuous).toBe(false);
  expect(reset.rows.map(r=>r.seq)).toEqual([3,4,5]);
  expect(trafficSeries([],samples(100)).continuous).toBe(false);
  expect(trafficSeries(series(100),[])).toEqual({rows:[],continuous:false});
});

test('traffic scale has headroom and stays steady across small changes',()=>{
  const scale=trafficScale(samples(1300));
  expect(scale>1300).toBe(true);
  expect(trafficScale(samples(1100),scale)).toBe(scale);
  expect(trafficScale(samples(900),scale)).toBe(scale);
  expect(trafficScale(samples(2500),scale)>scale).toBe(true);
  expect(trafficScale(samples(0),16384)).toBe(1024);
});

test('zero, single and non-finite samples stay finite',()=>{
  const single=trafficSeries([],samples(0));
  expect(single.rows).toEqual([{down:0,up:0,seq:0}]);
  expect(trafficDomain(single.rows)).toEqual([0.5-TRAFFIC_WINDOW,0.5]);
  expect(trafficDomain([])).toEqual([0.5-TRAFFIC_WINDOW,0.5]);
  expect(trafficSeries([],[{down:Number.NaN,up:-5}]).rows).toEqual([{down:0,up:0,seq:0}]);
});

test('the x axis keeps a fixed 72-second window as history grows and slides',()=>{
  const first=series(100,300,200);
  const grown=trafficSeries(first,samples(100,300,200,400)).rows;
  const before=trafficDomain(first),after=trafficDomain(grown);
  expect(before[1]-before[0]).toBe(TRAFFIC_WINDOW);
  expect(after[1]-after[0]).toBe(TRAFFIC_WINDOW);
  expect(after[0]-before[0]).toBe(1);
  expect(after[1]-after[0]).toBe(before[1]-before[0]);
  const full=Array.from({length:TRAFFIC_WINDOW},(_,seq)=>({down:100+seq,up:10,seq}));
  const slid=trafficSeries(full,[...full.slice(1).map(({down,up})=>({down,up})),{down:900,up:10}]).rows;
  const fullDomain=trafficDomain(full),slidDomain=trafficDomain(slid);
  expect(fullDomain).toEqual([-0.5,TRAFFIC_WINDOW-0.5]);
  expect(slidDomain).toEqual([0.5,TRAFFIC_WINDOW+0.5]);
  expect(slidDomain[1]-slidDomain[0]).toBe(TRAFFIC_WINDOW);
});

test('monotone resampling stays on the recorded samples and never undershoots',()=>{
  const rows=series(0,1000,0,0,0);
  const dense=trafficSmooth(rows,4);
  expect(dense.length).toBe((rows.length-1)*4+1);
  for(const row of rows){
    const kept=dense.find(point=>point.seq===row.seq);
    expect(kept).toEqual(row);
  }
  for(let i=0;i<dense.length-1;i++){
    const a=dense[i],b=dense[i+1];
    expect(b.seq>a.seq).toBe(true);
    for(const key of ['down','up'] as const){
      const lo=Math.min(a[key],b[key]),hi=Math.max(a[key],b[key]);
      expect(a[key]>=0&&b[key]>=0).toBe(true);
      expect(a[key]<=hi+1e-6&&b[key]>=lo-1e-6).toBe(true);
    }
  }
  const wave=trafficSmooth(series(10,90,30,40,40,0),4);
  for(const point of wave){
    expect(point.down>=0&&point.down<=90).toBe(true);
    expect(point.up>=0&&point.up<=22.5).toBe(true);
  }
});

test('monotone resampling is linear for two samples and a no-op when empty',()=>{
  expect(trafficSmooth([])).toEqual([]);
  const single=series(100);
  expect(trafficSmooth(single,4)).toEqual(single);
  const two=trafficSmooth(series(100,300),2);
  expect(two.map(row=>row.seq)).toEqual([0,0.5,1]);
  expect(two.map(row=>row.down)).toEqual([100,200,300]);
  expect(trafficSmooth(series(100,300),1).map(row=>({down:row.down,up:row.up}))).toEqual(samples(100,300));
});
