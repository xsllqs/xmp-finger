package backend
import("testing";"os";"os/exec";"path/filepath";"encoding/json";"time";"strconv";"strings")
// Read-only interactive-browser diagnostic helper. Does not solve challenges,
// enter credentials, or change user profiles. Runs only with explicit fixture paths.
func TestControlCompatibilityProbe(t *testing.T){
 folder:=os.Getenv("ANT_COMPAT_DIR");if folder==""{t.Skip("explicit read-only probe required")}
 binary:=os.Getenv("ANT_COMPAT_BINARY");proxy:=os.Getenv("ANT_COMPAT_PROXY")
 if binary==""||!strings.HasPrefix(proxy,"http://127.0.0.1:"){t.Fatal("isolated proxy and binary required")}
 a:=controlTestApp(t)
 profile:=&BrowserProfile{ProfileId:"compat-probe",ProfileName:"Compatibility probe",CoreId:controlFuryCoreID,FingerprintArgs:[]string{"--fingerprint=1","--window-size=1366,900","--lang=en-US","--accept-lang=en-US,en","--timezone=America/Los_Angeles"}}
 if controlOfficialBinary(binary){profile.CoreId=controlOfficialCoreID}
 args:=[]string{"--user-data-dir="+filepath.Join(folder,"browser-data"),"--remote-debugging-port=0","--proxy-server="+proxy,"--no-first-run","--no-default-browser-check","--window-size=1366,900","--lang=en-US","about:blank"}
 if os.Getenv("ANT_COMPAT_SOFTWARE")=="1"{args=append(args,controlGraphicsFlags("software")...)}
 cmd:=exec.Command(binary,args...);cleanup,err:=controlPrepareFuryCommand(cmd,profile);if err!=nil{t.Fatal(err)};defer cleanup()
 if err=cmd.Start();err!=nil{t.Fatal(err)}
 done:=make(chan error,1);go func(){done<-cmd.Wait()}();port:=0
 defer func(){if port>0{_,_=cdpBrowserCallResult(port,"Browser.close",map[string]any{})};select{case <-done:case <-time.After(5*time.Second):controlStopGraphicsProbe(cmd);<-done}}()
 for deadline:=time.Now().Add(10*time.Second);time.Now().Before(deadline);{
  if raw,err:=os.ReadFile(filepath.Join(folder,"browser-data","DevToolsActivePort"));err==nil{port,_=strconv.Atoi(strings.Split(string(raw),"\n")[0]);if port>0{break}}
  time.Sleep(50*time.Millisecond)
 }
 if port==0{t.Fatal("probe endpoint missing")}
 if os.Getenv("ANT_COMPAT_CONTROLLER")=="1"{if err=a.controlStartScreen(profile,port);err!=nil{t.Fatal(err)}}
 data,_:=json.Marshal(map[string]any{"pid":cmd.Process.Pid,"port":port,"controller":os.Getenv("ANT_COMPAT_CONTROLLER")=="1"})
 if err=os.WriteFile(filepath.Join(folder,"ready.json"),data,0600);err!=nil{t.Fatal(err)}
 for deadline:=time.Now().Add(100*time.Second);time.Now().Before(deadline);{
  if _,err:=os.Stat(filepath.Join(folder,"finish"));err==nil{return}
  select{case err:= <-done:done<-err;return;case <-time.After(200*time.Millisecond):}
 }
 t.Fatal("probe exceeded bounded observation interval")
}
