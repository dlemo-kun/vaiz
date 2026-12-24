package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	stdFlag := flag.String("standard", "ntsc", "Estándar de vídeo analógico (ntsc o pal)")
	scanFlag := flag.Bool("scanlines", true, "Simular líneas de barrido CRT")
	grilleFlag := flag.Bool("grille", true, "Simular máscara de fósforos RGB")
	flag.Parse()

	target := ""
	if flag.NArg() > 0 {
		target = flag.Arg(0)
	}
	if target == "" {
		log.Fatal("Uso: vaiz [-standard ntsc|pal] <archivo_imagen_video_o_vaiz | http://url/stream>")
	}

	exeDir, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	baseDir := filepath.Dir(exeDir)
	playerBin := findBin(baseDir, "vaiz-player")
	streamBin := findBin(baseDir, "vaiz-stream")

	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		runCmd(playerBin,
			"-stream", target,
			fmt.Sprintf("-scanlines=%v", *scanFlag),
			fmt.Sprintf("-grille=%v", *grilleFlag),
		)
		return
	}

	if strings.EqualFold(filepath.Ext(target), ".vaiz") {
		runCmd(playerBin,
			"-in", target,
			fmt.Sprintf("-scanlines=%v", *scanFlag),
			fmt.Sprintf("-grille=%v", *grilleFlag),
		)
		return
	}

	// Cualquier otro formato de imagen o vídeo: emitir en memoria con vaiz-stream y abrir vaiz-player
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("No se pudo reservar puerto local: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	streamCmd := exec.Command(streamBin,
		"-in", target,
		"-addr", addr,
		"-standard", *stdFlag,
	)
	streamCmd.Stdout = os.Stdout
	streamCmd.Stderr = os.Stderr
	if err := streamCmd.Start(); err != nil {
		log.Fatalf("Error iniciando vaiz-stream: %v", err)
	}
	defer func() {
		if streamCmd.Process != nil {
			_ = streamCmd.Process.Kill()
		}
	}()

	// Esperar brevemente a que el servidor HTTP local esté listo
	streamURL := fmt.Sprintf("http://%s/stream", addr)
	for i := 0; i < 30; i++ {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	runCmd(playerBin,
		"-stream", streamURL,
		fmt.Sprintf("-scanlines=%v", *scanFlag),
		fmt.Sprintf("-grille=%v", *grilleFlag),
	)
}

func findBin(dir, name string) string {
	candidates := []string{
		filepath.Join(dir, name+".exe"),
		filepath.Join(dir, name),
		name + ".exe",
		name,
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return name
}

func runCmd(bin string, args ...string) {
	cmd := exec.Command(bin, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		log.Fatalf("Error ejecutando %s: %v", bin, err)
	}
}
