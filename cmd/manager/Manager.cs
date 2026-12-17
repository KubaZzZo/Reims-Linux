using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Text;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;

sealed class Manager : Form {
    public sealed class VM {
        public string Name {get;set;}
        public string State {get;set;}
        public string Directory {get;set;}
        public string Ports {get;set;}
        public int SSH {get;set;}
        public override string ToString() { return Name + "   ·   " + State; }
    }
    public sealed class Reply { public VM[] VMs {get;set;} public string Error {get;set;} }
    readonly ComboBox machines = new ComboBox(), direction = new ComboBox();
    readonly TextBox user = new TextBox(), identity = new TextBox(), known = new TextBox();
    readonly TextBox ports = new TextBox(), ssh = new TextBox(), keys = new TextBox(), folder = new TextBox();
    readonly TextBox log = new TextBox();
    readonly CheckBox writable = new CheckBox();
    readonly Dictionary<string, Process> tasks = new Dictionary<string, Process>();
    readonly string bin = AppDomain.CurrentDomain.BaseDirectory;
    readonly Color blue = Color.FromArgb(23, 92, 186);
    readonly Panel connection = new Panel(), sharing = new Panel();
    readonly Button refresh = new Button(), save = new Button();
    bool pending, closing;
    VM Current { get { return machines.SelectedItem as VM; } }

    [STAThread]
    static void Main(string[] args) {
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        var utf8=new UTF8Encoding(false);
        Console.SetIn(new StreamReader(Console.OpenStandardInput(),utf8));
        Console.SetOut(new StreamWriter(Console.OpenStandardOutput(),utf8){AutoFlush=true});
        if (args.Length == 2 && args[0] == "--pick") {
            if (args[1] == "folder") {
                using (var dialog = new FolderBrowserDialog())
                    if (dialog.ShowDialog() == DialogResult.OK) Console.WriteLine(dialog.SelectedPath);
            } else if (args[1] == "file") {
                using (var dialog = new OpenFileDialog())
                    if (dialog.ShowDialog() == DialogResult.OK) Console.WriteLine(dialog.FileName);
            }
            return;
        }
        Application.Run(new Manager());
    }

    T Place<T>(Control parent, T item, int x, int y, int w, int h, string text) where T : Control {
        parent.Controls.Add(item);
        item.SetBounds(x, y, w, h);
        item.Text = text;
        return item;
    }
    Label Note(Control parent, string text, int x, int y, int w) {
        return Place(parent, new Label { TextAlign=ContentAlignment.MiddleLeft }, x,y,w,30,text);
    }
    Button ActionButton(Control parent, string text, int x, int y, int w, Action click) {
        Button b = Place(parent, new Button(),x,y,w,34,text);
        b.Click += delegate { click(); };
        return b;
    }
    void PathBox(Control parent, TextBox field, string name, int y, bool directory) {
        Note(parent,name,12,y,112);
        Place(parent,field,126,y+2,450,28,"");
        ActionButton(parent,"浏览…",586,y-2,90, delegate {
            if (directory) {
                using (var dialog = new FolderBrowserDialog())
                    if (dialog.ShowDialog(this)==DialogResult.OK) field.Text=dialog.SelectedPath;
            } else {
                using (var dialog = new OpenFileDialog())
                    if (dialog.ShowDialog(this)==DialogResult.OK) field.Text=dialog.FileName;
            }
        });
    }
    Manager() {
        Text="Reims Linux   /   宿客管理";
        Font=new Font("Microsoft YaHei UI",10);
        AutoScaleDimensions=new SizeF(96,96);
        AutoScaleMode=AutoScaleMode.Dpi;
        BackColor=Color.FromArgb(245,247,251);
        ForeColor=Color.FromArgb(35,47,65);
        ClientSize=new Size(740,640);
        StartPosition=FormStartPosition.CenterScreen;
        AutoScroll=true;
        Note(this,"Linux",22,18,90).Font=new Font(Font.FontFamily,16,FontStyle.Bold);
        machines.DropDownStyle=ComboBoxStyle.DropDownList;
        Place(this,machines,126,19,460,30,"");
        machines.SelectedIndexChanged+=delegate {
            VM vm=Current;
            ports.Text=vm==null?"":vm.Ports;
            ssh.Text=vm==null?"":vm.SSH.ToString();
            user.Clear(); identity.Clear(); known.Clear(); keys.Clear(); folder.Clear(); writable.Checked=false;
            UpdateState();
        };
        Place(this,refresh,596,15,116,34,"刷新列表").Click+=delegate { Request(false); };
        Place(this,connection,12,59,710,125,"");
        Note(connection,"Linux 账号",12,0,110);
        Place(connection,user,126,2,180,28,"");
        Note(connection,"仅使用已核对的 SSH 主机密钥",322,0,350);
        PathBox(connection,identity,"身份文件",42,false);
        PathBox(connection,known,"known_hosts",84,false);
        var tabs=Place(this,new TabControl(),22,194,690,286,"");
        var guest=new TabPage("Guest Tools");
        var network=new TabPage("端口映射");
        var share=new TabPage("共享目录");
        tabs.TabPages.AddRange(new[]{guest,network,share});
        foreach(TabPage page in tabs.TabPages) page.BackColor=Color.White;
        ActionButton(guest,"检测版本",14,12,110,()=>Tool("detect"));
        ActionButton(guest,"首次安装",134,12,110,()=>Tool("ensure"));
        ActionButton(guest,"安装 / 更新",254,12,120,()=> {
            if (Confirm("替换当前来宾程序并保留上一版？")) Tool("install");
        });
        ActionButton(guest,"回退",384,12,90,()=> { if (Confirm("恢复上一版 Guest Tools？")) Tool("rollback"); });
        ActionButton(guest,"卸载",484,12,90,()=> { if (Confirm("删除 Guest Tools 和授权标记？")) Tool("uninstall"); });
        direction.DropDownStyle=ComboBoxStyle.DropDownList;
        direction.Items.AddRange(new[]{"Windows → Linux","Linux → Windows","双向文本"});
        direction.SelectedIndex=0;
        Place(guest,direction,14,60,204,30,direction.Text);
        Toggle(guest,"剪贴板",230,57,()=>Tool("clipboard","-direction",new[]{"host-to-guest","guest-to-host","bidirectional"}[direction.SelectedIndex]));
        Toggle(guest,"窗口跟随",406,57,()=>Tool("follow"));
        var drop=Place(guest,new Button {AllowDrop=true,BackColor=Color.FromArgb(229,240,255),ForeColor=blue,FlatStyle=FlatStyle.Flat},14,105,650,70,"拖放一个 Windows 文件到这里，或点击选择   →   ~/Reims-Inbox");
        drop.DragEnter+=(s,e)=> { if(e.Data.GetDataPresent(DataFormats.FileDrop)) e.Effect=DragDropEffects.Copy; };
        drop.DragDrop+=(s,e)=>SendFiles(e.Data.GetData(DataFormats.FileDrop) as string[]);
        drop.Click+=delegate { using(var d=new OpenFileDialog()) if(d.ShowDialog(this)==DialogResult.OK) SendFiles(d.FileNames); };
        Note(guest,"在来宾中分别启用 allow-clipboard、allow-resize 和 allow-drop。",14,179,650);
        Note(guest,"仅同步新复制的文本，可能含敏感信息。文件上限 1 GiB，重名时拒绝覆盖。",14,208,655);
        Note(network,"SSH 端口",14,15,110);
        Place(network,ssh,130,18,130,28,"");
        Note(network,"0 表示禁用，Guest Tools 需要 SSH",275,15,390);
        Note(network,"TCP 映射",14,60,110);
        Place(network,ports,130,62,508,28,"");
        Note(network,"宿主:来宾，多条用逗号分隔，例如 18080:8080,15173:5173。留空清除。",14,100,650);
        Note(network,"仅监听 Windows 回环地址。停机后保存全部映射，下次启动生效。",14,132,650);
        Place(network,save,14,182,170,36,"保存端口设置").Click+=delegate { Request(true); };
        Place(share,sharing,0,0,680,100,"");
        PathBox(sharing,keys,"配对目录",15,true);
        PathBox(sharing,folder,"共享目录",58,true);
        Place(share,writable,14,106,310,30,"允许来宾写入、替换及删除文件");
        ActionButton(share,"创建配对",325,103,130,()=>Start("pair","reims-share","pair","--keys",keys.Text,"--ip","10.0.2.2"));
        Toggle(share,"共享",473,103,()=>Start("共享","reims-share","serve","--keys",keys.Text,"--listen","127.0.0.1:9443",writable.Checked?"--rw":"--ro","work="+folder.Text));
        Note(share,"新配对请填写尚不存在的私有目录。只将 guest 子目录安全交付给来宾。",14,145,650);
        Note(share,"来宾使用 10.0.2.2:9443 访问 work。停止共享前请先完成写回并卸载。",14,178,650);
        Note(this,"操作记录     ·     关闭窗口将停止本窗口启动的任务",22,486,680);
        Place(this,log,22,520,690,100,"");
        log.Multiline=true; log.ReadOnly=true; log.ScrollBars=ScrollBars.Vertical;log.BackColor=Color.White;
        Shown+=delegate { Request(false); };
        FormClosing+=(s,e)=> {
            if(tasks.Count>0 && !Confirm("关闭将中断当前任务。共享目录已完成写回并卸载？")){ e.Cancel=true; return; }
            closing=true;
            foreach(var p in tasks.Values) p.StandardInput.Close();
        };
    }
    bool Confirm(string question) {
        return MessageBox.Show(this,question,Text,MessageBoxButtons.YesNo,MessageBoxIcon.Question,MessageBoxDefaultButton.Button2)==DialogResult.Yes;
    }
    void Log(string message) {
        if (closing) return;
        if(log.TextLength>16000) log.Clear();
        log.AppendText(DateTime.Now.ToString("HH:mm:ss")+"   "+message+Environment.NewLine);
    }
    void Toggle(Control parent,string label,int x,int y,Action start) {
        var b=ActionButton(parent,"启动"+label,x,y,158,()=> {
            Process p;
            if(tasks.TryGetValue(label,out p)) p.StandardInput.Close(); else start();
        });
        buttons.Add(label,b);
    }
    readonly Dictionary<string,Button> buttons = new Dictionary<string,Button>();
    void UpdateState() {
        machines.Enabled=refresh.Enabled=!pending && tasks.Count==0;
        connection.Enabled=machines.Enabled && Current!=null;
        save.Enabled=connection.Enabled && Current.State=="stopped";
        direction.Enabled=!tasks.ContainsKey("剪贴板");
        sharing.Enabled=writable.Enabled=!tasks.ContainsKey("共享") && !tasks.ContainsKey("pair");
        foreach(var pair in buttons) pair.Value.Text=(tasks.ContainsKey(pair.Key)?"停止":"启动")+pair.Key;
    }
    async void Request(bool write) {
        int n=0;
        if(write && !int.TryParse(ssh.Text,out n)){ Log("请输入有效的 SSH 端口"); return; }
        string name=Current==null?Environment.GetCommandLineArgs().Skip(1).FirstOrDefault():Current.Name;
        pending=true; UpdateState();
        try {
            var json=new JavaScriptSerializer();
            Console.WriteLine(json.Serialize(new {Action=write?"ports":"list",Name=name,SSH=n,Ports=ports.Text}));
            string line=await Task.Run(()=>Console.ReadLine());
            if(closing) return;
            if(line==null) { Log("驱动已断开，请从 Reims-Go 桌面重新打开"); return; }
            var reply=json.Deserialize<Reply>(line);
            if(!String.IsNullOrEmpty(reply.Error)){ Log(reply.Error); return; }
            machines.Items.Clear();
            machines.Items.AddRange(reply.VMs??new VM[0]);
            if(machines.Items.Count==0) Log("请先在 Reims-Go 创建 Linux 虚拟机");
            else {
                machines.SelectedIndex=String.IsNullOrEmpty(name)?0:Array.FindIndex(reply.VMs,v=>v.Name==name);
                if(Current==null) Log("请选择此插件管理的 Linux 虚拟机");
                Log(write?"已保存，下次启动生效":"已读取虚拟机配置");
            }
        } catch(Exception ex) { Log(ex.Message); }
        finally { pending=false; UpdateState(); }
    }
    void SendFiles(string[] paths) {
        if(paths==null || paths.Length!=1 || !File.Exists(paths[0])){ Log("请选择一个普通文件");return; }
        Tool("send","-file",paths[0]);
    }
    void Tool(string op, params string[] options) {
        if((op=="install" || op=="uninstall" || op=="rollback" || op=="ensure") && (tasks.ContainsKey("剪贴板") || tasks.ContainsKey("窗口跟随"))){ Log("请先停止剪贴板和窗口跟随");return; }
        if(Current==null || Current.State!="running"){ Log("请启动虚拟机并刷新列表");return; }
        string key=op=="clipboard"?"剪贴板":op=="follow"?"窗口跟随":"Guest Tools";
        var args=new List<string>{"-vm-dir",Current.Directory,"-user",user.Text,"-identity",identity.Text,"-known-hosts",known.Text,"-guest",Path.Combine(bin,"reims-guest")};
        args.AddRange(options); args.Add(op);
        Start(key,"reims-tools",args.ToArray());
    }
    static string Quote(string arg) {
        if(arg.Contains("\"") || arg.Contains("\r") || arg.Contains("\n")) throw new ArgumentException("参数含无效字符");
        return "\""+arg+new string('\\',arg.Length-arg.TrimEnd('\\').Length)+"\"";
    }
    async void Start(string key,string exe,params string[] args) {
        if((key=="pair" && tasks.ContainsKey("共享")) || (key=="共享" && tasks.ContainsKey("pair"))){ Log("请先结束共享或配对");return; }
        if(pending || tasks.ContainsKey(key)){ Log("请等待当前操作完成"); return; }
        if(Current==null){ Log("请先选择虚拟机");return; }
        using(var p=new Process()) {
            try {
                var config=new ProcessStartInfo(Path.Combine(bin,exe+".exe"),String.Join(" ",args.Select(Quote))) {
                    UseShellExecute=false,CreateNoWindow=true,RedirectStandardInput=true,
                    RedirectStandardOutput=true,RedirectStandardError=true,
                    StandardErrorEncoding=Encoding.UTF8,StandardOutputEncoding=Encoding.UTF8
                };
                config.EnvironmentVariables["REIMS_MANAGER_PIPE"]="1";
                p.StartInfo=config;
                p.SynchronizingObject=this;
                DataReceivedEventHandler output=(s,e)=> {
                    if(e.Data!=null && !closing) Log(key+"   "+e.Data);
                };
                p.OutputDataReceived+=output; p.ErrorDataReceived+=output;
                p.Start(); tasks.Add(key,p); UpdateState(); Log(key+"   正在运行");
                p.BeginErrorReadLine(); p.BeginOutputReadLine();
                await Task.Run(()=>p.WaitForExit());
                Log(key+(p.ExitCode==0?"   已结束":"   失败，请检查操作记录"));
            } catch(Exception ex) { Log(ex.Message); }
            finally { tasks.Remove(key); if(!closing) UpdateState(); }
        }
    }
}
