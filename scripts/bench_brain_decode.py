import json,sys,time,urllib.request,subprocess,glob,re
KEY=open('/var/lib/jarvis/engine/strata-api-key').read().strip()
H={'Authorization':'Bearer '+KEY,'Content-Type':'application/json'}
def metrics():
    r=urllib.request.Request('http://127.0.0.1:11434/metrics',headers={'Authorization':'Bearer '+KEY,'Accept':'application/openmetrics-text'})
    t=urllib.request.urlopen(r).read().decode()
    d=a=0
    for l in t.splitlines():
        if l.startswith('vllm:spec_decode_num_draft_tokens_total'): d=float(l.split()[-1])
        if l.startswith('vllm:spec_decode_num_accepted_tokens_total'): a=float(l.split()[-1])
    return d,a
def run(prompt,max_tokens):
    body=json.dumps({'model':'qwen4-35b-a3b-ud-iq4_xs','messages':[{'role':'user','content':prompt}],'max_tokens':max_tokens,'temperature':0,'stream':True,'stream_options':{'include_usage':True},'chat_template_kwargs':{'enable_thinking':False}}).encode()
    d0,a0=metrics()
    t0=time.time();first=None;n=0;usage=None
    with urllib.request.urlopen(urllib.request.Request('http://127.0.0.1:11434/v1/chat/completions',body,H)) as r:
        for l in r:
            l=l.decode().strip()
            if not l.startswith('data:') or l.endswith('[DONE]'): continue
            j=json.loads(l[5:])
            if j.get('usage'): usage=j['usage']
            for c in j.get('choices',[]):
                dl=c.get('delta',{})
                if dl.get('content') or dl.get('reasoning_content'):
                    if first is None: first=time.time()
                    n+=1
    t1=time.time();d1,a1=metrics()
    ct=(usage or {}).get('completion_tokens',n); pt=(usage or {}).get('prompt_tokens')
    dec=ct/(t1-first) if first and t1>first else 0
    return dict(prompt_tokens=pt,completion_tokens=ct,ttfb_s=round(first-t0,2),decode_tps=round(dec,1),accept=round((a1-a0)/(d1-d0),3) if d1>d0 else None)
code="Write a complete, well-commented Python implementation of an LRU cache, a trie, a priority queue and a rate limiter with unit tests for each. Be long and thorough."
ctx=''.join(open(f).read() for f in sorted(glob.glob(__import__('os').path.join(__import__('os').path.dirname(__import__('os').path.abspath(__file__)),'..','docs','*.md'))))
ctx=ctx[:62000]
P={'short_chat':("Explain in three sentences why the sky is blue.",200),
   'code_2k':(code,2048),
   'prompt_20k':("Summarise the following documents in 10 bullet points.\n\n"+ctx,256)}
out={}
run("hi",8)
for k,(p,m) in P.items():
    rs=[run(p,m) for _ in range(int(sys.argv[2]) if len(sys.argv)>2 else 2)]
    out[k]=rs; print(k,rs,flush=True)
json.dump(out,open(sys.argv[1],'w'),indent=1)
