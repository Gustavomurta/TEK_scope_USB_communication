# TBS1062_CURVE_V04

V04 mantém a aquisição USBTMC da V03 e acrescenta conversão de escala, medições e visualização.

## Requisitos
- Windows 10/11
- Go 1.25.1 ou compatível
- Driver WinUSB já funcional para o TBS1062
- Osciloscópio Tektronix TBS1062 conectado por USB

## Compilar
```powershell
go mod download
go build -o TBS1062_CURVE_V04.exe .
```

## Executar
```powershell
.\TBS1062_CURVE_V04.exe CH1
```
ou
```powershell
.\TBS1062_CURVE_V04.exe CH2
```

## Arquivos gerados
- `TBS1062_CH1_preamble.txt`: preamble original recebido do instrumento.
- `TBS1062_CH1_waveform.bin`: amostras digitais brutas (8 bits por ponto).
- `TBS1062_CH1_waveform.csv`: índice, tempo, código e tensão de cada amostra.
- `TBS1062_CH1_waveform.svg`: gráfico vetorial que pode ser aberto no navegador.
- `TBS1062_CH1_measurements.txt`: estatísticas e medições estimadas.

## Conversões
O programa interpreta os campos do preamble:
- `X(i) = XZERO + i * XINCR`
- `Y(i) = (D(i) - YOFF) * YMULT + YZERO`

As medições de frequência e duty cycle são estimadas por cruzamentos do limiar entre mínimo e máximo do registro. Para sinais com ruído, overshoot ou duty variável, compare com as medições do próprio osciloscópio.

## Observações
- A transferência USBTMC usa os endpoints já validados na V03: Bulk IN `0x85` e Bulk OUT `0x06`.
- O programa não espera padding USBTMC opcional após o payload, pois o TBS1062 usado no teste não o entregou e o bloco IEEE 488.2 é delimitado pelo tamanho declarado.
- O código precisa ser compilado e testado no Windows conectado ao instrumento; não foi possível validar hardware nesta execução.
