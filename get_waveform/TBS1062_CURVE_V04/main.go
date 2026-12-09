// TBS1062_CURVE_V04 - USBTMC waveform acquisition, conversion, measurements and SVG plot.
// Based on the user's validated V03 USBTMC transfer implementation.
// Usage: TBS1062_CURVE_V04.exe [CH1|CH2]
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/gousb"
)

const (
	vid              = gousb.ID(0x0699)
	pid              = gousb.ID(0x03B0)
	usbTMCHeaderSize = 12
	maxTMCResponse   = 1 << 20
)

type TMC struct {
	in  *gousb.InEndpoint
	out *gousb.OutEndpoint
	tag byte
}

func (t *TMC) nextTag() byte {
	t.tag++
	if t.tag == 0 {
		t.tag = 1
	}
	return t.tag
}
func (t *TMC) sendSCPI(command string) error {
	payload := []byte(command)
	tag := t.nextTag()
	packet := make([]byte, usbTMCHeaderSize+len(payload))
	packet[0] = 0x01
	packet[1] = tag
	packet[2] = ^tag
	binary.LittleEndian.PutUint32(packet[4:8], uint32(len(payload)))
	packet[8] = 1
	copy(packet[12:], payload)
	for len(packet)%4 != 0 {
		packet = append(packet, 0)
	}
	n, err := t.out.Write(packet)
	if err != nil {
		return fmt.Errorf("USB OUT %q: %w", command, err)
	}
	if n != len(packet) {
		return fmt.Errorf("USB OUT %q: escrita incompleta %d/%d", command, n, len(packet))
	}
	return nil
}
func (t *TMC) requestTMC(maxBytes uint32) (byte, error) {
	tag := t.nextTag()
	r := make([]byte, 12)
	r[0] = 2
	r[1] = tag
	r[2] = ^tag
	binary.LittleEndian.PutUint32(r[4:8], maxBytes)
	n, e := t.out.Write(r)
	if e != nil {
		return 0, fmt.Errorf("REQUEST_DEV_DEP_MSG_IN: %w", e)
	}
	if n != len(r) {
		return 0, fmt.Errorf("REQUEST incompleto %d/%d", n, len(r))
	}
	return tag, nil
}
func readExactUSB(ep *gousb.InEndpoint, b []byte, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	total := 0
	for total < len(b) {
		n, e := ep.ReadContext(ctx, b[total:])
		total += n
		if e != nil {
			return total, e
		}
		if n == 0 {
			return total, io.ErrNoProgress
		}
	}
	return total, nil
}
func (t *TMC) readTMC(expectedTag byte) ([]byte, bool, error) {
	h := make([]byte, 12)
	if _, e := readExactUSB(t.in, h, 5*time.Second); e != nil {
		return nil, false, fmt.Errorf("cabeçalho USBTMC: %w", e)
	}
	if h[0] != 2 {
		return nil, false, fmt.Errorf("MsgID inesperado 0x%02X: % X", h[0], h)
	}
	if h[2] != ^h[1] {
		return nil, false, fmt.Errorf("bTagInverse inválido: % X", h)
	}
	if h[1] != expectedTag {
		return nil, false, fmt.Errorf("bTag recebido 0x%02X, esperado 0x%02X", h[1], expectedTag)
	}
	size := binary.LittleEndian.Uint32(h[4:8])
	if size > maxTMCResponse {
		return nil, false, fmt.Errorf("TransferSize excessivo: %d", size)
	}
	log.Printf("USBTMC IN header: % X | TransferSize=%d | bmTransferAttributes=0x%02X", h, size, h[8])
	payload := make([]byte, int(size))
	n, e := readExactUSB(t.in, payload, 5*time.Second)
	if e != nil {
		return nil, false, fmt.Errorf("payload incompleto %d/%d: %w", n, size, e)
	}
	// In this instrument capture, a 1-byte alignment pad may not be delivered.
	// Do not wait for it: EOM and TransferSize delimit the message data.
	return payload, (h[8] & 1) != 0, nil
}
func (t *TMC) query(command string) ([]byte, error) {
	if e := t.sendSCPI(command); e != nil {
		return nil, e
	}
	var all []byte
	for part := 0; part < 65; part++ {
		tag, e := t.requestTMC(4096)
		if e != nil {
			return nil, e
		}
		chunk, eom, e := t.readTMC(tag)
		if e != nil {
			return nil, e
		}
		all = append(all, chunk...)
		log.Printf("USBTMC %s: parte %d = %d bytes; total=%d; EOM=%t", command, part+1, len(chunk), len(all), eom)
		if len(all) > maxTMCResponse {
			return nil, errors.New("resposta excedeu limite")
		}
		if eom {
			return all, nil
		}
	}
	return nil, fmt.Errorf("muitas partes USBTMC em %q", command)
}
func parseBlock(r []byte) ([]byte, error) {
	start := strings.IndexByte(string(r), '#')
	if start < 0 {
		return nil, fmt.Errorf("bloco IEEE 488.2 não encontrado: %q", preview(r, 80))
	}
	if start+2 > len(r) {
		return nil, errors.New("cabeçalho # incompleto")
	}
	nd := int(r[start+1] - '0')
	if nd < 1 || nd > 9 || start+2+nd > len(r) {
		return nil, errors.New("dígitos de tamanho inválidos")
	}
	n, e := strconv.Atoi(string(r[start+2 : start+2+nd]))
	if e != nil || n < 0 {
		return nil, errors.New("tamanho inválido")
	}
	a := start + 2 + nd
	z := a + n
	if z > len(r) {
		return nil, fmt.Errorf("bloco incompleto: esperado %d, disponível %d", n, len(r)-a)
	}
	return r[a:z], nil
}
func preview(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}

type Scale struct {
	XInc, XZero, YMult, YZero, YOff float64
	Points                          int
}

func parsePreamble(b []byte) (Scale, error) {
	f := strings.Split(strings.TrimSpace(string(b)), ";")
	if len(f) < 15 {
		return Scale{}, fmt.Errorf("preamble tem %d campos; esperado pelo menos 15", len(f))
	}
	num := func(i int) (float64, error) { return strconv.ParseFloat(strings.TrimSpace(f[i]), 64) }
	var s Scale
	var e error
	if s.XInc, e = num(8); e != nil {
		return s, fmt.Errorf("XINCR: %w", e)
	}
	if s.XZero, e = num(10); e != nil {
		return s, fmt.Errorf("XZERO: %w", e)
	}
	if s.YMult, e = num(12); e != nil {
		return s, fmt.Errorf("YMULT: %w", e)
	}
	if s.YZero, e = num(13); e != nil {
		return s, fmt.Errorf("YZERO: %w", e)
	}
	if s.YOff, e = num(14); e != nil {
		return s, fmt.Errorf("YOFF: %w", e)
	}
	s.Points, _ = strconv.Atoi(strings.TrimSpace(f[5]))
	return s, nil
}

type Measurements struct {
	Min, Max, Mean, Vpp     float64
	Rising, Falling         []int
	Frequency, Period, Duty float64
}

func analyze(data []byte, s Scale) Measurements {
	m := Measurements{Min: math.Inf(1), Max: math.Inf(-1)}
	volts := make([]float64, len(data))
	sum := 0.0
	for i, d := range data {
		v := (float64(d)-s.YOff)*s.YMult + s.YZero
		volts[i] = v
		if v < m.Min {
			m.Min = v
		}
		if v > m.Max {
			m.Max = v
		}
		sum += v
	}
	if len(data) > 0 {
		m.Mean = sum / float64(len(data))
		m.Vpp = m.Max - m.Min
	}
	threshold := (m.Min + m.Max) / 2
	high := false
	if len(volts) > 0 {
		high = volts[0] >= threshold
	}
	for i := 1; i < len(volts); i++ {
		now := volts[i] >= threshold
		if now && !high {
			m.Rising = append(m.Rising, i)
		}
		if !now && high {
			m.Falling = append(m.Falling, i)
		}
		high = now
	}
	if len(m.Rising) >= 2 {
		periodSamples := make([]float64, 0, len(m.Rising)-1)
		for i := 1; i < len(m.Rising); i++ {
			periodSamples = append(periodSamples, float64(m.Rising[i]-m.Rising[i-1]))
		}
		avg := 0.0
		for _, v := range periodSamples {
			avg += v
		}
		avg /= float64(len(periodSamples))
		m.Period = avg * s.XInc
		if m.Period > 0 {
			m.Frequency = 1 / m.Period
		}
		widths := []float64{}
		for _, r := range m.Rising {
			for _, f := range m.Falling {
				if f > r {
					widths = append(widths, float64(f-r)*s.XInc)
					break
				}
			}
		}
		if len(widths) > 0 {
			w := 0.0
			for _, v := range widths {
				w += v
			}
			m.Duty = 100 * w / float64(len(widths)) / m.Period
		}
	}
	return m
}
func writeCSV(name string, data []byte, s Scale) error {
	var b strings.Builder
	b.WriteString("index,time_s,time_ms,code,voltage_V\n")
	for i, d := range data {
		t := s.XZero + float64(i)*s.XInc
		v := (float64(d)-s.YOff)*s.YMult + s.YZero
		fmt.Fprintf(&b, "%d,%.12g,%.9f,%d,%.6f\n", i, t, t*1000, d, v)
	}
	return os.WriteFile(name, []byte(b.String()), 0644)
}
func writeSVG(name string, data []byte, s Scale, m Measurements) error {
	const W, H = 1400.0, 720.0
	const L, R, T, B = 90.0, 35.0, 65.0, 90.0
	pw, ph := W-L-R, H-T-B
	if len(data) == 0 {
		return errors.New("sem amostras para plotar")
	}
	t0 := s.XZero
	t1 := s.XZero + float64(len(data)-1)*s.XInc
	if t1 == t0 {
		t1 = t0 + 1
	}
	vmin := m.Min
	vmax := m.Max
	if vmax <= vmin {
		vmin -= 1
		vmax += 1
	}
	pad := (vmax - vmin) * 0.12
	if pad == 0 {
		pad = 1
	}
	vmin -= pad
	vmax += pad
	x := func(i int) float64 { return L + float64(i)/float64(max(1, len(data)-1))*pw }
	y := func(v float64) float64 { return T + (vmax-v)/(vmax-vmin)*ph }
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="1400" height="720" viewBox="0 0 1400 720"><rect width="100%%" height="100%%" fill="white"/><text x="90" y="32" font-family="Arial" font-size="22" font-weight="bold">Tektronix TBS1062 - CH waveform</text><text x="90" y="53" font-family="Arial" font-size="12" fill="#555">%d samples | X increment %.6g s | Y multiplier %.6g V/code</text>`, len(data), s.XInc, s.YMult))
	for k := 0; k <= 10; k++ {
		xx := L + float64(k)*pw/10
		tv := t0 + (t1-t0)*float64(k)/10
		fmt.Fprintf(&b, `<line x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f" stroke="#ddd"/><text x="%.2f" y="%.2f" text-anchor="middle" font-family="Arial" font-size="12" fill="#333">%.3f</text>`, xx, T, xx, T+ph, xx, T+ph+22, tv*1000)
	}
	for k := 0; k <= 8; k++ {
		vv := vmin + (vmax-vmin)*float64(k)/8
		yy := y(vv)
		fmt.Fprintf(&b, `<line x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f" stroke="#ddd"/><text x="%.2f" y="%.2f" text-anchor="end" font-family="Arial" font-size="12" fill="#333">%.2f</text>`, L, yy, L+pw, yy, L-12, yy+4, vv)
	}
	b.WriteString(`<rect x="90" y="65" width="1275" height="565" fill="none" stroke="#555"/><polyline fill="none" stroke="#1769aa" stroke-width="1.7" points="`)
	for i, d := range data {
		v := (float64(d)-s.YOff)*s.YMult + s.YZero
		fmt.Fprintf(&b, "%.2f,%.2f ", x(i), y(v))
	}
	b.WriteString(`"/>`)
	fmt.Fprintf(&b, `<text x="727" y="690" text-anchor="middle" font-family="Arial" font-size="14">Tempo (ms)</text><text x="20" y="350" transform="rotate(-90 20 350)" text-anchor="middle" font-family="Arial" font-size="14">Tensão (V)</text><text x="930" y="85" font-family="Arial" font-size="13" fill="#222">Vmin %.3f V | Vmax %.3f V | Vpp %.3f V | Média %.3f V</text><text x="930" y="105" font-family="Arial" font-size="13" fill="#222">F %.3f Hz | T %.3f ms | Duty %.2f%%</text></svg>`, m.Min, m.Max, m.Vpp, m.Mean, m.Frequency, m.Period*1000, m.Duty)
	return os.WriteFile(name, []byte(b.String()), 0644)
}
func writeReport(name string, s Scale, m Measurements, n int) error {
	txt := fmt.Sprintf("TBS1062 - relatório de aquisição\nAmostras: %d\nXINCR: %.12g s\nXZERO: %.12g s\nYMULT: %.12g V/código\nYZERO: %.12g V\nYOFF: %.12g\nVmin: %.6f V\nVmax: %.6f V\nVpp: %.6f V\nVmedio: %.6f V\nFrequência estimada: %.6f Hz\nPeríodo estimado: %.6f ms\nDuty cycle estimado: %.3f %%\nTransições de subida: %v\nTransições de descida: %v\n", n, s.XInc, s.XZero, s.YMult, s.YZero, s.YOff, m.Min, m.Max, m.Vpp, m.Mean, m.Frequency, m.Period*1000, m.Duty, m.Rising, m.Falling)
	return os.WriteFile(name, []byte(txt), 0644)
}
func main() {
	channel := "CH1"
	if len(os.Args) > 1 {
		channel = strings.ToUpper(os.Args[1])
	}
	if channel != "CH1" && channel != "CH2" {
		log.Fatalf("canal inválido %q; use CH1 ou CH2", channel)
	}
	started := time.Now()
	ctx := gousb.NewContext()
	defer ctx.Close()
	dev, e := ctx.OpenDeviceWithVIDPID(vid, pid)
	if e != nil {
		log.Fatalf("abrindo TBS1062: %v", e)
	}
	if dev == nil {
		log.Fatal("TBS1062 não encontrado (VID 0699 / PID 03B0)")
	}
	defer dev.Close()
	if e = dev.SetAutoDetach(true); e != nil {
		log.Fatalf("SetAutoDetach: %v", e)
	}
	cfg, e := dev.Config(1)
	if e != nil {
		log.Fatalf("Config(1): %v", e)
	}
	defer cfg.Close()
	intf, e := cfg.Interface(0, 0)
	if e != nil {
		log.Fatalf("Interface(0,0): %v", e)
	}
	defer intf.Close()
	in, e := intf.InEndpoint(0x85)
	if e != nil {
		log.Fatalf("Endpoint IN 0x85: %v", e)
	}
	out, e := intf.OutEndpoint(0x06)
	if e != nil {
		log.Fatalf("Endpoint OUT 0x06: %v", e)
	}
	tmc := &TMC{in: in, out: out}
	for _, cmd := range []string{"HEADER OFF;VERBOSE OFF", "DATA:SOURCE " + channel, "DATA:ENCdg RPBINARY", "DATA:WIDTH 1", "DATA:START 1", "DATA:STOP 2500"} {
		if e = tmc.sendSCPI(cmd); e != nil {
			log.Fatalf("configurando %q: %v", cmd, e)
		}
	}
	pre, e := tmc.query("WFMPre?")
	if e != nil {
		log.Fatalf("WFMPre?: %v", e)
	}
	if e = os.WriteFile("TBS1062_"+channel+"_preamble.txt", pre, 0644); e != nil {
		log.Fatal(e)
	}
	scale, e := parsePreamble(pre)
	if e != nil {
		log.Fatalf("interpretando preamble: %v", e)
	}
	resp, e := tmc.query("CURVE?")
	if e != nil {
		log.Fatalf("CURVE?: %v", e)
	}
	wave, e := parseBlock(resp)
	if e != nil {
		log.Fatalf("CURVE? bloco: %v", e)
	}
	if len(wave) == 0 {
		log.Fatal("CURVE? sem amostras")
	}
	if e = os.WriteFile("TBS1062_"+channel+"_waveform.bin", wave, 0644); e != nil {
		log.Fatal(e)
	}
	m := analyze(wave, scale)
	base := "TBS1062_" + channel
	if e = writeCSV(base+"_waveform.csv", wave, scale); e != nil {
		log.Fatal(e)
	}
	if e = writeSVG(base+"_waveform.svg", wave, scale, m); e != nil {
		log.Fatal(e)
	}
	if e = writeReport(base+"_measurements.txt", scale, m, len(wave)); e != nil {
		log.Fatal(e)
	}
	log.Printf("Aquisição concluída: %d pontos; duração total %.3f s", len(wave), time.Since(started).Seconds())
	log.Printf("Vmin=%.3f V Vmax=%.3f V Vpp=%.3f V Média=%.3f V", m.Min, m.Max, m.Vpp, m.Mean)
	if m.Frequency > 0 {
		log.Printf("Frequência=%.3f Hz Período=%.3f ms Duty=%.2f%%", m.Frequency, m.Period*1000, m.Duty)
	} else {
		log.Printf("Não foi possível estimar frequência: menos de duas bordas de subida")
	}
	log.Printf("Arquivos gerados: %s_waveform.bin, %s_waveform.csv, %s_waveform.svg, %s_measurements.txt", base, base, base, base)
}
