package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"golang.org/x/term"
)

const (
	svcName  = "Pult"
	sasEvent = `Global\PultSAS`
	sasKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	sasValue = "SoftwareSASGeneration"
)

var (
	dataDir  = filepath.Join(os.Getenv("ProgramData"), "Pult")
	instDir  = filepath.Join(os.Getenv("ProgramFiles"), "Pult")
	instExe  = filepath.Join(instDir, "pult.exe")
	tailExe  = filepath.Join(os.Getenv("ProgramFiles"), "Tailscale", "tailscale.exe")
	stdin    = bufio.NewReader(os.Stdin)
	errAbort = errors.New("отменено")
)

func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "service": // так программу запускает диспетчер служб
		logToFile()
		if err := svc.Run(svcName, service{}); err != nil {
			log.Print("служба: ", err)
			os.Exit(1)
		}
	case "agent":
		logToFile()
		if err := agent(); err != nil {
			log.Print("агент: ", err)
			os.Exit(1)
		}
	case "try": // запуск без установки, данные в указанной папке
		if len(os.Args) != 3 {
			fmt.Println("pult.exe try <папка>")
			os.Exit(2)
		}
		dataDir = os.Args[2]
		if err := agent(); err != nil {
			log.Fatal(err)
		}
	case "":
		menu()
	default:
		fmt.Println("Запустите pult.exe без параметров, откроется меню.")
	}
}

func logToFile() {
	p := filepath.Join(dataDir, "pult.log")
	if i, err := os.Stat(p); err == nil && i.Size() > 2<<20 {
		os.Rename(p, p+".old")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(f)
	}
}

func agent() error {
	platformInit()
	cfg, err := loadConfig(dataDir)
	if err != nil {
		return err
	}
	if cfg.Hash == "" {
		return errors.New("пароль не задан")
	}
	s := &Server{cfg: cfg, in: newInput(), newCap: newCapturer}
	s.peers.run, s.peers.probe = runTool(tailExe), probePult
	log.Print("агент слушает 127.0.0.1:" + port)
	hs := &http.Server{Addr: "127.0.0.1:" + port, Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	return hs.ListenAndServe()
}

// ---- Служба ----
// Держит агента запущенным в том сеансе, который сейчас на мониторе.

type service struct{}

func (service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	// Не давать компьютеру засыпать, пока служба работает. Состояние
	// привязано к потоку, поэтому держим его в отдельной горутине.
	stop := make(chan struct{})
	finished := make(chan struct{})
	go keepAwake(stop)
	go sasLoop()
	go supervise(stop, finished)
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for r := range req {
		switch r.Cmd {
		case svc.Interrogate:
			st <- r.CurrentStatus
		case svc.Stop, svc.Shutdown:
			st <- svc.Status{State: svc.StopPending}
			close(stop)
			<-finished
			return false, 0
		}
	}
	return false, 0
}

func supervise(stop, finished chan struct{}) {
	defer close(finished)
	job, err := windows.CreateJobObject(nil, nil)
	if err == nil {
		var li windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		li.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&li)), uint32(unsafe.Sizeof(li)))
	}
	var proc windows.Handle
	var sess uint32
	kill := func() {
		if proc != 0 {
			windows.TerminateProcess(proc, 0)
			windows.WaitForSingleObject(proc, 5000)
			windows.CloseHandle(proc)
			proc = 0
		}
	}
	defer kill()
	for {
		cur := windows.WTSGetActiveConsoleSessionId()
		if proc != 0 {
			if ev, _ := windows.WaitForSingleObject(proc, 0); ev == windows.WAIT_OBJECT_0 || cur != sess {
				kill()
			}
		}
		if proc == 0 && cur != 0xFFFFFFFF {
			if p, err := spawn(cur); err != nil {
				log.Print("запуск агента: ", err)
			} else {
				proc, sess = p, cur
				if job != 0 {
					windows.AssignProcessToJobObject(job, p)
				}
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func spawn(sess uint32) (windows.Handle, error) {
	var self, tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
		return 0, err
	}
	defer self.Close()
	if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityIdentification, windows.TokenPrimary, &tok); err != nil {
		return 0, err
	}
	defer tok.Close()
	if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sess)), 4); err != nil {
		return 0, fmt.Errorf("сеанс %d: %w", sess, err)
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	cl, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "agent"}))
	if err != nil {
		return 0, err
	}
	si := windows.StartupInfo{Desktop: windows.StringToUTF16Ptr(`winsta0\default`)}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, nil, cl, nil, nil, false, windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

func keepAwake(stop chan struct{}) {
	p := kernel32.NewProc("SetThreadExecutionState")
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		p.Call(1) // ES_SYSTEM_REQUIRED: сбросить таймер сна
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

func sasLoop() {
	h, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(sasEvent))
	if h == 0 {
		log.Print("событие Ctrl+Alt+Del: ", err)
		return
	}
	send := windows.NewLazySystemDLL("sas.dll").NewProc("SendSAS")
	for {
		if ev, err := windows.WaitForSingleObject(h, windows.INFINITE); err != nil || ev != windows.WAIT_OBJECT_0 {
			return
		}
		if send.Find() == nil {
			send.Call(0)
		}
	}
}

// ---- Установка ----

func menu() {
	if !windows.GetCurrentProcessToken().IsElevated() {
		exe, _ := os.Executable()
		err := windows.ShellExecute(0, windows.StringToUTF16Ptr("runas"), windows.StringToUTF16Ptr(exe), nil, nil, windows.SW_SHOWNORMAL)
		if err != nil {
			fmt.Println("Нужны права администратора:", err)
			pause()
		}
		return
	}
	for {
		installed := exists(instExe)
		fmt.Println("\n=== Пульт " + version + " ===")
		if !installed {
			fmt.Println("1. Установить")
		} else {
			fmt.Println("1. Обновить программу\n2. Сменить пароль (выход на всех устройствах)\n3. Настроить доступ через Tailscale\n4. Удалить")
		}
		fmt.Println("0. Выход")
		c := ask("Выбор", "")
		var err error
		switch {
		case c == "0" || c == "":
			return
		case c == "1":
			err = install()
		case c == "2" && installed:
			err = changePassword()
		case c == "3" && installed:
			setupTailscale()
		case c == "4" && installed:
			err = uninstall()
		}
		if err != nil {
			fmt.Println("Ошибка:", err)
		}
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }
func pause()               { fmt.Print("Нажмите Enter..."); stdin.ReadString('\n') }

func ask(q, def string) string {
	if def != "" {
		q += " [" + def + "]"
	}
	fmt.Print(q + ": ")
	s, _ := stdin.ReadString('\n')
	if s = strings.TrimSpace(s); s == "" {
		return def
	}
	return s
}

func askPassword() (string, error) {
	for {
		fmt.Printf("Придумайте пароль для Пульта (от %d символов, при вводе не виден): ", minPassLen)
		a, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			return "", err
		}
		if len(a) == 0 {
			return "", errAbort
		}
		if len([]rune(string(a))) < minPassLen {
			fmt.Println("Слишком короткий.")
			continue
		}
		fmt.Print("Ещё раз: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			return "", err
		}
		if string(a) == string(b) {
			return string(a), nil
		}
		fmt.Println("Пароли не совпали.")
	}
}

func install() error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	// Настройки доступны только системе и администраторам.
	if out, err := exec.Command("icacls", dataDir, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F").CombinedOutput(); err != nil {
		return fmt.Errorf("права на %s: %v %s", dataDir, err, out)
	}
	cfg, err := loadConfig(dataDir)
	if err != nil {
		return err
	}
	fresh := cfg.Hash == ""
	if fresh {
		p, err := askPassword()
		if err != nil {
			return err
		}
		cfg.setPassword(p)
		cfg.FilesDir = ask("Папка для обмена файлами", filepath.Join(os.Getenv("USERPROFILE"), "Downloads", "Pult"))
		if !filepath.IsAbs(cfg.FilesDir) {
			return errors.New("нужен полный путь к папке")
		}
		if err := os.MkdirAll(cfg.FilesDir, 0o755); err != nil {
			return err
		}
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(svcName)
	if err == nil {
		if err := stopService(s); err != nil {
			s.Close()
			return err
		}
	}
	if err := copySelf(); err != nil {
		return err
	}
	if s == nil {
		s, err = m.CreateService(svcName, instExe, mgr.Config{StartType: mgr.StartAutomatic, DisplayName: "Пульт", Description: "Удалённый рабочий стол (личный)"}, "service")
		if err != nil {
			return err
		}
		s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 3 * time.Second}}, 3600)
	}
	defer s.Close()
	// Разрешить службе нажимать Ctrl+Alt+Del. Уже заданную политику не трогаем.
	if k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, sasKey, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
		if _, _, err := k.GetIntegerValue(sasValue); errors.Is(err, registry.ErrNotExist) {
			cfg.SASSet = k.SetDWordValue(sasValue, 1) == nil
		}
		k.Close()
	}
	if err := cfg.save(); err != nil {
		return err
	}
	if err := s.Start(); err != nil {
		return err
	}
	if !waitAgent() {
		return fmt.Errorf("служба запущена, но агент не отвечает, смотрите %s", filepath.Join(dataDir, "pult.log"))
	}
	fmt.Println("Готово: служба работает и запускается вместе с Windows.")
	if fresh {
		setupTailscale()
	}
	return nil
}

func waitAgent() bool {
	for i := 0; i < 20; i++ {
		if r, err := http.Get("http://127.0.0.1:" + port + "/manifest.webmanifest"); err == nil {
			r.Body.Close()
			return r.StatusCode == 200
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

func copySelf() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.EqualFold(self, instExe) {
		return nil
	}
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		return err
	}
	in, err := os.Open(self)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(instExe)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func stopService(s *mgr.Service) error {
	s.Control(svc.Stop)
	for i := 0; i < 40; i++ {
		q, err := s.Query()
		if err != nil {
			return err
		}
		if q.State == svc.Stopped {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("служба не останавливается")
}

func withService(f func(s *mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(svcName)
	if err != nil {
		return err
	}
	defer s.Close()
	return f(s)
}

func changePassword() error {
	p, err := askPassword()
	if err != nil {
		return err
	}
	return withService(func(s *mgr.Service) error {
		if err := stopService(s); err != nil {
			return err
		}
		cfg, err := loadConfig(dataDir)
		if err == nil {
			cfg.setPassword(p)
			err = cfg.save()
		}
		if e := s.Start(); err == nil {
			err = e
		}
		if err == nil {
			fmt.Println("Пароль изменён.")
		}
		return err
	})
}

func uninstall() error {
	if strings.ToLower(ask("Удалить Пульт? Папка с вашими файлами останется. (да/нет)", "нет")) != "да" {
		return nil
	}
	err := withService(func(s *mgr.Service) error {
		if err := stopService(s); err != nil {
			return err
		}
		return s.Delete()
	})
	if err != nil {
		return err
	}
	if cfg, err := loadConfig(dataDir); err == nil && cfg.SASSet {
		if k, err := registry.OpenKey(registry.LOCAL_MACHINE, sasKey, registry.SET_VALUE); err == nil {
			k.DeleteValue(sasValue)
			k.Close()
		}
	}
	if st, ok := serveStatus(); ok && strings.Contains(st, "127.0.0.1:"+port) {
		exec.Command(tailExe, "serve", "--https=443", "off").Run()
	}
	os.RemoveAll(dataDir)
	if self, _ := os.Executable(); strings.EqualFold(self, instExe) {
		fmt.Println("Удалено. Папку", instDir, "удалите вручную после закрытия окна.")
	} else {
		os.RemoveAll(instDir)
		fmt.Println("Удалено.")
	}
	return nil
}

func yes(q string) bool {
	a := strings.ToLower(ask(q+" (да/нет)", "да"))
	return a == "да" || a == "д" || a == "y" || a == "yes"
}

func loggedIn() bool {
	var q struct{ BackendState string }
	b, err := exec.Command(tailExe, "status", "--json").Output()
	return err == nil && json.Unmarshal(b, &q) == nil && q.BackendState == "Running"
}

func serveStatus() (string, bool) {
	b, err := exec.Command(tailExe, "serve", "status").CombinedOutput()
	return string(b), err == nil
}

func setupTailscale() {
	cmd := "tailscale serve --bg " + port
	manual := "Установите Tailscale с https://tailscale.com/download, войдите и выберите в этом меню пункт 3."
	if !exists(tailExe) {
		if !yes("Для связи с телефоном нужен бесплатный Tailscale. Установить его сейчас?") {
			fmt.Println(manual)
			return
		}
		c := exec.Command("winget", "install", "--id", "Tailscale.Tailscale", "-e", "--source", "winget", "--accept-package-agreements", "--accept-source-agreements")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil || !exists(tailExe) {
			fmt.Println("Не получилось установить автоматически.", manual)
			return
		}
	}
	if !loggedIn() {
		fmt.Println("Сейчас откроется вход в Tailscale. На телефоне и ноуте войдите в тот же аккаунт.")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		c := exec.CommandContext(ctx, tailExe, "login")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		err := c.Run()
		cancel()
		if err != nil || !loggedIn() {
			fmt.Println("Вход не завершён. Войдите в Tailscale через значок в трее и выберите пункт 3.")
			return
		}
	}
	// Связь должна работать и до входа в Windows.
	if out, err := exec.Command(tailExe, "set", "--unattended=true").CombinedOutput(); err != nil {
		fmt.Printf("Не удалось включить Run unattended, включите его в меню значка Tailscale: %s\n", out)
	}
	st, ok := serveStatus()
	if !ok {
		fmt.Println("Tailscale не отвечает. Войдите в него и выберите пункт 3 ещё раз.\n" + st)
		return
	}
	if !strings.Contains(st, "127.0.0.1:"+port) {
		if !strings.Contains(st, "No serve config") {
			fmt.Println("В Tailscale уже настроена другая публикация, я её не трогаю:\n" + st + "\nНастройте вручную, например: tailscale serve --bg --https=8443 " + port)
			return
		}
		fmt.Println("Если ниже появится ссылка, откройте её и включите HTTPS, это нужно один раз.")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		c := exec.CommandContext(ctx, tailExe, "serve", "--bg", port)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			fmt.Println("Не получилось:", err, "\nВыполните вручную от администратора:", cmd)
			return
		}
	}
	var q struct{ Self struct{ DNSName string } }
	if b, err := exec.Command(tailExe, "status", "--json").Output(); err == nil && json.Unmarshal(b, &q) == nil && q.Self.DNSName != "" {
		u := "https://" + strings.TrimSuffix(q.Self.DNSName, ".") + "/"
		fmt.Println("\nНаведите камеру телефона (Tailscale на нём должен быть включён):")
		fmt.Println(qrText(u))
		fmt.Println("Или откройте на телефоне и ноуте:\n\n    " + u + "\n")
	}
}
