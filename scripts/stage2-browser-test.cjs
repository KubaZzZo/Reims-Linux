// Exercise the actual page script with a deterministic scheduling clock.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const page = fs.readFileSync(__dirname+'/stage2-browser.html','utf8');
const script = page.match(/<script>([\s\S]*?)<\/script>/)[1];

function canvasStub(){
 return {getContext(name){return name==='2d'?{clearRect(){},beginPath(){},arc(){},fill(){}}:null;}};
}

function legacyTimelineCheck(){
 let clock=0, queue=[], posted, keyListener, resizeListener, anchorRequests=0;
 const status={textContent:''};
 const context={
  URLSearchParams,location:{search:'?mode=test&inputSource=xdotool-XTEST-guest'},
  document:{visibilityState:'visible',querySelector(s){return s==='#status'?status:canvasStub();},
   addEventListener(name,fn){if(name==='keydown')keyListener=fn;}},
  performance:{now(){return clock+3;},timeOrigin:100000},
  innerWidth:1920,innerHeight:1080,devicePixelRatio:1,screen:{width:1920,height:1080},
  addEventListener(name,fn){if(name==='resize')resizeListener=fn;},
  requestAnimationFrame(fn){queue.push(fn);},window:{},
  fetch(url,opts){
   if(url.startsWith('/anchor'))anchorRequests++;
   else posted=JSON.parse(opts.body);
   return Promise.resolve({ok:true,status:201});
  },
 };
 vm.createContext(context);vm.runInContext(script,context);
 while(clock<23000 && queue.length){
  clock+=clock===3000?1515:20;
  if(clock===2500)keyListener({key:'a',isTrusted:true,timeStamp:clock});
  if(clock===2600){context.innerWidth=1280;context.innerHeight=720;resizeListener();}
  const callbacks=queue;queue=[];for(const fn of callbacks)fn(clock);
 }
 assert(posted);
 assert.equal(anchorRequests,0);
 assert.equal(Object.hasOwn(posted,'browserGuestAnchors'),false);
 assert.equal(posted.mode,'test');
 assert.equal(posted.schemaVersion,2);
 assert.equal(posted.frameIntervals.max,1515);
 assert.equal(posted.longFrameContexts.length,1);
 assert.equal(posted.longFrameContexts[0].interval,1515);
 assert.equal(posted.inputSamples[0].source,'xdotool-XTEST-guest');
 assert.equal(posted.inputSamples[0].nextRAFCallback,posted.inputSamples[0].nextRAF+3);
 assert.equal(posted.inputSamples[0].handlerToRAFMs,0);
 assert.equal(posted.resizeEvents[0].width,1280);
 assert.deepEqual(posted.frameIntervals.samples,posted.frames.filter(f=>f.measured&&f.interval!==null).map(f=>f.interval));
}

async function anchoredTimelineCheck(badIdentity,bootId='boot-anchor-test'){
 let clock=0, queue=[], posted, keyListener;
 const fetchCalls=[];
 const status={textContent:''};
 const context={
  URLSearchParams,AbortController,setTimeout,clearTimeout,
  crypto:{randomUUID(){return 'page-anchor-test';}},
  location:{search:'?mode=test&anchors=1&inputSource=xdotool-XTEST-guest'},
  document:{visibilityState:'visible',querySelector(s){return s==='#status'?status:canvasStub();},
   addEventListener(name,fn){if(name==='keydown')keyListener=fn;}},
  performance:{now(){return clock+3;},timeOrigin:100000},
  innerWidth:1920,innerHeight:1080,devicePixelRatio:1,screen:{width:1920,height:1080},
  addEventListener(){},
  requestAnimationFrame(fn){queue.push(fn);},window:{},
  fetch(url,opts){
   if(url.startsWith('/anchor?')){
    const query=new URLSearchParams(url.slice(url.indexOf('?')+1));
    const phase=query.get('phase'), sequence=Number(query.get('sequence'));
    fetchCalls.push({phase,sequence});
    assert.equal(opts.cache,'no-store');
    assert(opts.signal instanceof AbortSignal);
    if(phase==='after-measurement'){
     keyListener({key:'z',isTrusted:true,timeStamp:clock});
     queue.shift()(clock+1);
    }
    const guestReceive=1_000_000_000+Math.round((clock+3)*1_000_000)+sequence*1_000_000;
    return Promise.resolve({
     ok:true,status:200,
     text:()=>Promise.resolve(JSON.stringify({
      pageId:badIdentity?'wrong-page':query.get('pageId'),phase,sequence,
      guestBootId:bootId,
      guestReceiveMonotonicNs:String(guestReceive),
      guestSendMonotonicNs:String(guestReceive+100000),
     })),
    });
   }
   if(url==='/result'){
    posted=JSON.parse(opts.body);
    return Promise.resolve({ok:true,status:201});
   }
   throw Error('Unexpected fetch '+url);
  },
 };
 vm.createContext(context);vm.runInContext(script,context);
 for(let spins=0;spins<500 && !queue.length;spins++)await new Promise(resolve=>setTimeout(resolve,5));
 assert(fetchCalls.length>=3,'pre-warmup anchor burst did not complete');
 let guard=0;
 while(clock<23000 && !posted && guard++<5000){
  if(!queue.length){await new Promise(resolve=>setTimeout(resolve,1));continue;}
  clock+=clock===3000?1515:20;
  if(clock===2500)keyListener({key:'a',isTrusted:true,timeStamp:clock});
  const callbacks=queue;queue=[];for(const fn of callbacks)fn(clock);
  await new Promise(resolve=>setImmediate(resolve));
 }
 for(let spins=0;spins<500 && !posted;spins++)await new Promise(resolve=>setTimeout(resolve,5));
 assert(posted,'anchored page did not save its result');
 return {posted,fetchCalls};
}

async function main(){
 legacyTimelineCheck();
 const good=await anchoredTimelineCheck(false);
 const anchors=good.posted.browserGuestAnchors;
 assert(anchors);
 assert.equal(anchors.valid,true);
 assert.deepEqual(anchors.errors,[]);
 assert.equal(anchors.schemaVersion,1);
 assert.equal(anchors.pageId,'page-anchor-test');
 assert.equal(anchors.guestBootId,'boot-anchor-test');
 const count=phase=>anchors.samples.filter(sample=>sample.phase===phase).length;
 assert.equal(count('before-warmup'),3);
 assert(count('measuring')>=3);
 assert.equal(count('after-measurement'),3);
 assert.deepEqual(anchors.samples.map(sample=>sample.sequence),anchors.samples.map((_,i)=>i));
 assert.equal(anchors.samples[0].guestProcessingNs,'100000');
 assert.equal(anchors.samples[0].browserRoundTripMs,0);
 assert.equal(good.fetchCalls[0].phase,'before-warmup');
 assert(good.fetchCalls.some(call=>call.phase==='measuring'));
 assert.equal(good.fetchCalls.at(-1).phase,'after-measurement');
 assert.equal(good.posted.validVisibleRun,true);
 assert.deepEqual(good.posted.inputSamples.map(sample=>sample.key),['a']);
 assert.equal(good.fetchCalls.length,11);

 const bad=await anchoredTimelineCheck(true);
 assert.equal(bad.posted.browserGuestAnchors.valid,false);
 assert(bad.posted.browserGuestAnchors.errors.length>=3);
 assert.equal(bad.posted.browserGuestAnchors.samples.length,0);
 assert.equal(bad.posted.browserGuestAnchors.guestBootId,null);
 const missing=await anchoredTimelineCheck(false,null);
 assert.equal(missing.posted.browserGuestAnchors.valid,false);
 assert.equal(missing.posted.browserGuestAnchors.samples.length,0);
 assert(missing.posted.browserGuestAnchors.errors.every(row=>row.error.includes('boot identity unavailable')));
 console.log('Browser legacy timeline plus opt-in three-phase anchor checks passed');
}

main().catch(error=>{console.error(error);process.exitCode=1;});
