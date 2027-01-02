import { platform } from "nsh";
import process from "process";

const delay = (ms:number) => new Promise<void>(resolve => setTimeout(resolve, ms));
const maxBytes = 32 * 1024 * 1024;

export function backendAssetPath(os: string = platform.os): string {
  return os === "windows" ? "asset:/gopurr-desktop.exe" : "asset:/gopurr-desktop";
}

export interface StdioEvent {
  id: number;
  kind: string;
  value?: any;
}

export function routeStdioLine(
  line: string,
  onReply: (id: number, result: any, error?: string) => void,
  onEvent?: (event: StdioEvent) => void,
) {
  const frame = JSON.parse(line);
  if (frame && typeof frame === "object" && frame.event && frame.id === undefined) {
    onEvent?.(frame.event as StdioEvent);
    return;
  }
  onReply(frame.id, frame.result, frame.error);
}

export function startBackend(
  onExit:(code:number|null)=>void,
  launchArgs:string[],
  onEvent?:(event:StdioEvent)=>void,
) {
  const links = launchArgs.filter(arg=>/^(gopurr|clash):\/\//.test(arg));
  // Older runners ignore the additional option and have no drain method.
  const options = {stdin:"pipe" as const, shutdownGraceMs:1800};
  const child = process.spawn(backendAssetPath(), ["--native-backend", "--stdio", "--", ...links], options);
  const pipe=child as typeof child & {drain?:()=>Promise<void>};
  let drains=0;
  const pending = new Map<number, (result:any, failure?:string)=>void>();
  let sequence = 0;
  let stopped = false;
  let writes = Promise.resolve();
  let buffer = "";

  function fail(message:string) {
    stopped = true;
    for (const finish of pending.values()) finish(null, message);
  }

  child.on("exit", result => {
    fail("Go backend exited");
    onExit(result.code ?? null);
  });
  child.on("stderr", text => console.log(text.trimEnd()));
  // NSH's lines mode caps a line at 8 MiB. The native protocol allows 32 MiB.
  child.on("stdout", text => {
    const lines = text.split("\n");
    lines[0] = buffer + lines[0];
    buffer = lines.pop()!;
    for (const line of lines) {
      try {
        routeStdioLine(line, (id, result, failure) => pending.get(id)?.(result, failure), onEvent);
      } catch {
        fail("Invalid backend reply");
        child.end();
        return;
      }
    }
  });

  // One writer owns a complete frame. Never split a UTF-16 surrogate pair
  // or retry a chunk already accepted by NSH's 1 MiB stdin queue.
  async function send(frame:string) {
    for (let i=0; i<frame.length;) {
      let end = Math.min(i+65536, frame.length);
      const last = frame.charCodeAt(end-1);
      if (last>=0xd800 && last<=0xdbff) end--;
      const chunk = frame.slice(i,end);
      for (let retry=0;;retry++) {
        if (stopped) throw new Error("Backend unavailable");
        try { child.write(chunk); break; }
        catch (e:any) {
          if (e.code!=="ERR_NSH_QUOTA_EXCEEDED" || retry>=500) throw e;
          if (pipe.drain) {
            let timer:ReturnType<typeof setTimeout>|undefined;
            try {
              await Promise.race([pipe.drain(),new Promise<never>((_,reject)=>{
                timer=setTimeout(()=>reject(new Error("Backend stdin stalled")),5000);
              })]);
            } finally { if(timer!==undefined) clearTimeout(timer); }
            if (++drains===1 && launchArgs.includes("--smoke")) console.log("native stdin drained");
          } else await delay(10);
        }
      }
      i=end;
    }
  }

  return function request(method:string, params:any={}):Promise<any> {
    if (stopped) return Promise.reject(new Error("Go backend exited"));
    const id = ++sequence;
    const frame = JSON.stringify({id,method,params})+"\n";
    if (frame.length>maxBytes || (frame.length>maxBytes/3 && new TextEncoder().encode(frame).length>maxBytes)) {
      return Promise.reject(new Error("RPC exceeds 32 MiB"));
    }
    return new Promise((resolve,reject) => {
      const timer = setTimeout(()=>pending.get(id)?.(null,"Timeout: "+method),160000);
      pending.set(id,(value,failure)=>{
        clearTimeout(timer);
        pending.delete(id);
        if (failure) reject(new Error(failure));
        else resolve(value);
      });
      writes = writes.then(()=>pending.has(id) ? send(frame) : undefined).catch(e=>{
        fail(String(e));
        child.end();
      });
    });
  };
}
