'use strict';
// No browser or dependencies required. Execute the actual load function with
// deferred API responses, including a transport that ignores cancellation.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(__dirname+'/app.js','utf8');
const loadSource = source.slice(source.indexOf('async function load(reset)'),source.indexOf('function eventID()'));
function fixture(){
  const feed={children:[],replaceChildren(){this.children=[];},append(value){this.children.push(value);}};
  const more={disabled:false,hidden:false};
  const state={mode:'discover',cursor:'',busy:false,loadGeneration:0,loadAbort:null};
  const pending=[];const messages=[];
  const context={state,AbortController,URLSearchParams,$:s=>s==='#feed'?feed:more,message:v=>messages.push(v),card:v=>v,node:()=>({append(){}}),api:(path,options)=>new Promise((resolve,reject)=>pending.push({path,options,resolve,reject}))};
  vm.createContext(context);vm.runInContext(loadSource,context);
  return {state,feed,more,pending,messages,load:context.load};
}
test('latest navigation wins when prior response arrives last',async()=>{
  const f=fixture();const old=f.load(true);
  f.state.mode='hot';const latest=f.load(true);
  assert.equal(f.pending.length,2);
  assert.equal(f.pending[0].options.signal.aborted,true);
  assert.equal(f.pending[1].path,'/hot?limit=12');
  f.pending[1].resolve({items:['hot'],next_cursor:'hot-snapshot',has_more:true});await latest;
  f.pending[0].resolve({items:['old-discover'],next_cursor:'time-cursor',has_more:true});await old;
  assert.deepEqual(f.feed.children,['hot']);assert.equal(f.state.cursor,'hot-snapshot');
  const next=f.load(false);assert.equal(f.pending[2].path,'/hot?limit=12&cursor=hot-snapshot');
  f.pending[2].resolve({items:['next-hot'],has_more:false});await next;
  assert.deepEqual(f.feed.children,['hot','next-hot']);assert.equal(f.more.hidden,true);
});
test('stale failure cannot clear current busy state or show old errors',async()=>{
  const f=fixture();const old=f.load(true);f.state.mode='following';const latest=f.load(true);
  f.pending[0].reject(new Error('stale failure'));await old;
  assert.equal(f.state.busy,true);assert.equal(f.more.disabled,true);assert.equal(f.messages.includes('stale failure'),false);
  assert.equal(f.pending[1].path,'/feed?limit=12&mode=following');
  f.pending[1].resolve({items:['following'],has_more:false});await latest;
  assert.equal(f.state.busy,false);assert.equal(f.more.disabled,false);
});
