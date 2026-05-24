# Сборка wsdl-downloader для Windows
.PHONY: wsdl-downloader-windows

wsdl-downloader-windows:
	GOOS=windows GOARCH=amd64 go build -o wsdl-downloader.exe .
