import { expect, test } from 'nsh/test';
import { trafficDomain, trafficScale, trafficSeries } from './src/desktop/traffic';
const samples=(...values:number[])=>values.map(down=>({down,up:down/4}));
const series=(...values:number[])=>trafficSeries([],samples(...values)).rows;

test('rolling traffic keeps retained samples on their sequence numbers',()=>{
  const next=samples(300,200,400);
  const {rows,continuous}=trafficSeries(series(100,300,200),next);
  expect(continuous).toBe(true);
  expect(rows).toEqual(next.map((v,index)=>({...v,seq:index+1})));
  expect(trafficDomain(rows)).toEqual([0.5,3.5]);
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
  expect(trafficDomain(single.rows)).toEqual([-0.5,0.5]);
  expect(trafficDomain([])).toEqual([0,1]);
  expect(trafficSeries([],[{down:Number.NaN,up:-5}]).rows).toEqual([{down:0,up:0,seq:0}]);
});
