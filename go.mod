module github.com/GouthamSER/FileToLink-GO

// +heroku goVersion go1.25
// +heroku install .

go 1.24

require (
	github.com/gotd/td v0.130.0
	github.com/joho/godotenv v1.5.1
	github.com/shirou/gopsutil/v3 v3.24.5
	go.mongodb.org/mongo-driver v1.17.1
	go.uber.org/zap v1.27.0
)
