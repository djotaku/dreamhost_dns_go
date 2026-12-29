package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/adrg/xdg"
	"github.com/djotaku/dreamhostapi/v3"
	"gopkg.in/natefinch/lumberjack.v2"
)

type domainList struct {
	Domain string
	Names  []string
}

func (r domainList) String() string {
	var joinedSubdomains string
	for _, sub := range r.Names {
		joinedSubdomains = joinedSubdomains + sub + ", "
	}
	return fmt.Sprintf("Domain: %s\n With Sub-domains: %s\n", r.Domain, joinedSubdomains)
}

// credentials are the credentials needed to talk to the Dreamhost API
type credentials struct {
	ApiKey  string `json:"api_key"`
	Domains []domainList
}

func (r credentials) String() string {
	return fmt.Sprintf("With API Key %s you have the following domains and sub-domains being managed: %v", r.ApiKey, r.Domains)
}

// conditionalLog will print a log to the console if logActive true
func conditionalLog(message string, logActive bool) {
	if logActive {
		log.Println(message)
	}
}

// getHostIpAddress gets the outside IP address of the computer it's on
func getHostIpAddress(logActive bool) string {
	response, err := http.Get("https://api.ipify.org")
	if err != nil {
		logMessage := fmt.Sprintf("Error getting IP address, cannot continue. Error: %s", err)
		fmt.Println(logMessage)
		conditionalLog(logMessage, logActive)
		log.Fatal(logMessage)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		logMessage := fmt.Sprintf("Error getting IP address, cannot continue. Error: %s", err)
		fmt.Println(logMessage)
		conditionalLog(logMessage, logActive)
		log.Fatal(logMessage)
	}
	ipAddress := string(body)
	return string(ipAddress)
}

func getSettings(fileLogger *log.Logger, verbose *bool) *credentials {
	configFilePath, err := xdg.ConfigFile("dreamhostdns/settings.json")
	if err != nil {
		conditionalLog(err.Error(), *verbose)
		fileLogger.Fatal(err)
	}
	fmt.Printf("Looking for settings.jon. The file should be at the following path: %s\n", configFilePath)

	settingsJson, err := os.Open(configFilePath)
	// if os.Open returns an error then handle it
	if err != nil {
		fmt.Println("Unable to open the config file. Did you place it in the right spot?")
		conditionalLog(err.Error(), *verbose)
		fileLogger.Fatal(err)
	}
	defer func(settingsJson *os.File) {
		err := settingsJson.Close()
		if err != nil {
			errorString := fmt.Sprintf("Couldn't close the settings file. Error: %s", err)
			conditionalLog(errorString, *verbose)
			fileLogger.Fatal(errorString)

		}
	}(settingsJson)
	byteValue, _ := io.ReadAll(settingsJson)
	var settings *credentials
	err = json.Unmarshal(byteValue, &settings)
	if err != nil {
		fmt.Println("Check that you do not have errors in your JSON file.")
		errorString := fmt.Sprintf("Could not unmashal json: %s\n", err)
		conditionalLog(errorString, *verbose)
		fileLogger.Fatal(errorString)
	}
	return settings
}

func main() {

	logFilePath, _ := xdg.DataFile("dreamhostdns/dnsupdates.log")
	logFile, err := os.OpenFile(logFilePath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0775)
	if err != nil {
		log.Printf("Error %s\n", err)
	}
	fileLogger := log.New(logFile, "", log.LstdFlags)
	fileLogger.SetOutput(&lumberjack.Logger{
		Filename:   logFilePath,
		MaxSize:    1, // megabytes
		MaxBackups: 3,
		MaxAge:     28,   //days
		Compress:   true, // disabled by default
	})
	fmt.Printf("Logs can be found at: %s\n", logFilePath)
	fileLogger.Println("############ NEW SESSION ################")

	// parse CLI flags
	verbose := flag.Bool("v", false, "prints log output to the commandline.")
	flag.Parse()

	settings := getSettings(fileLogger, verbose)

	newIPAddress := getHostIpAddress(*verbose)
	fmt.Printf("IP address outside the NAT is: %s\n", newIPAddress)
	fileLogger.Printf("IP address outsite the NAT is %s\n", newIPAddress)
	fmt.Printf("Domains to update are: %s\n", settings.Domains)

	var successMessage strings.Builder
	successMessage.WriteString("The following domains successfully updated: ")
	for _, domain := range settings.Domains {
		// Get all the current DNS records for this domain
		dnsRecords, err := dreamhostapi.GetDNSRecords(settings.ApiKey, domain.Domain, nil)
		if err != nil {
			logMessage := fmt.Sprintf("Cannot continue without DNS records. Error: %s", err)
			fmt.Println(logMessage)
			conditionalLog(logMessage, *verbose)
			log.Fatal(logMessage)
		}
		// Get the current IP addresses assigned to the sub-domains
		currentDNSValues := make(map[string]string)
		for _, record := range dnsRecords.Data {
			currentDNSValues[record.Name] = record.Value
		}
		// If already has the IP address, do nothing. Otherwise either add or update the values
		var NoIp []dreamhostapi.DNSRecordInput
		for _, mySubdomain := range domain.Names {
			switch currentDNSValues[mySubdomain] {
			case newIPAddress:
				logString := fmt.Sprintf("%s is already set to IP address: %s", mySubdomain, newIPAddress)
				fileLogger.Println(logString)
				conditionalLog(logString, *verbose)
			case "":
				// no current value - needs to be added
				newIPLog := fmt.Sprintf("The following subdomain does not currently exist and needs to be added: %s", mySubdomain)
				conditionalLog(newIPLog, *verbose)
				fileLogger.Printf(newIPLog)
				newIP := dreamhostapi.Field{Ip: newIPAddress}
				recordToAdd := dreamhostapi.DNSRecordInput{Name: mySubdomain, Type: "A", Fields: newIP}
				NoIp = append(NoIp, recordToAdd)
			default:
				// IP exists, but needs to be updated
				updateIPLog := fmt.Sprintf("The following subdomain needs to be updated to the new IP: %s", mySubdomain)
				conditionalLog(updateIPLog, *verbose)
				fileLogger.Printf(updateIPLog)
				currentSubdomainRecord := dreamhostapi.DeletionRecord{Name: mySubdomain, Type: "A", Value: currentDNSValues[mySubdomain]}
				newIP := dreamhostapi.Field{Ip: newIPAddress}
				newSubdomainRecord := dreamhostapi.DNSRecordInput{Name: mySubdomain, Type: "A", Fields: newIP}
				recordToUpdate := dreamhostapi.DNSUpdateRecord{CurrentRecord: currentSubdomainRecord, NewRecord: newSubdomainRecord}
				updateResult, err := dreamhostapi.UpdateDNSRecord(settings.ApiKey, domain.Domain, recordToUpdate)
				updateResultString := fmt.Sprintf("Update record results: %s", updateResult)
				conditionalLog(updateResultString, *verbose)

				if err != nil {
					logMessage := fmt.Sprintf("An error occurred during DNS update.\nSubdomain: %s\nError: %s", mySubdomain, err)
					conditionalLog(logMessage, *verbose)
					log.Println(logMessage)
					fileLogger.Println(logMessage)
				} else {
					fileLogger.Printf(updateResultString)
					successMessage.WriteString(fmt.Sprintf("%s, ", mySubdomain))
				}
			}
		}
		// add the new domains in - if there are any subdomains that need to be created
		if NoIp != nil {
			createdResults, err := dreamhostapi.CreateDNSRecord(settings.ApiKey, domain.Domain, NoIp)
			createdResultsString := fmt.Sprintf("Create new DNS record result: %s", createdResults)
			conditionalLog(createdResultsString, *verbose)
			if err != nil {
				logMessage := fmt.Sprintf("An error occurred during creation of a new DNS record.\nSubdomain:%s. \nError: %s", domain.Domain, err)
				conditionalLog(logMessage, *verbose)
				log.Println(logMessage)
				fileLogger.Println(logMessage)
			} else {
				fileLogger.Printf(createdResultsString)
			}
		}
		fmt.Println(successMessage.String())
	}
}
