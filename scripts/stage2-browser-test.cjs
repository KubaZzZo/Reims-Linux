// Exercise the actual page script with a deterministic scheduling clock.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const page = fs.readFileSync(__dirname+'/stage2-browser.html','utf8');
const script = page.match(/<script>([\s\S]*?)<\/script>/)[1];
let clock=0, queue=[], posted, keyListener, resizeListener;
const canvas={getContext(name){return name==='2d'?{clearRect(){},beginPath(){},arc(){},fill(){}}:null;}};
const status={textContent:''};
const context={
 URLSearchParams,location:{search:'?mode=test&inputSource=xdotool-XTEST-guest'},
 document:{visibilityState:'visible',querySelector(s){return s==='#status'?status:canvas;},
  addEventListener(name,fn){if(name==='keydown')keyListener=fn;}},
 performance:{now(){return clock+3;},timeOrigin:100000},
 innerWidth:1920,innerHeight:1080,devicePixelRatio:1,screen:{width:1920,height:1080},
 addEventListener(name,fn){if(name==='resize')resizeListener=fn;},
 requestAnimationFrame(fn){queue.push(fn);},window:{},
 fetch(url,opts){posted=JSON.parse(opts.body);return Promise.resolve({ok:true});},
};
vm.createContext(context);vm.runInContext(script,context);
while(clock<23000 && queue.length){
 clock+=clock===3000?1515:20;
 if(clock===2500)keyListener({key:'a',isTrusted:true,timeStamp:clock});
 if(clock===2600){context.innerWidth=1280;context.innerHeight=720;resizeListener();}
 const callbacks=queue;queue=[];for(const fn of callbacks)fn(clock);
}
assert(posted);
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
console.log('Browser timeline, long-frame context, resize and software input checks passed');
