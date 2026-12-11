pipeline {
    agent any

    options {
        timestamps()
        skipDefaultCheckout(true)
    }

    stages {
        stage('Checkout') {
            steps {
                checkout scm
            }
        }

        stage('Environment') {
            steps {
                sh 'go version'
                sh 'git rev-parse HEAD'
            }
        }

        stage('Build') {
            steps {
                sh 'mkdir -p build'
                sh 'go build -o build/news-cli ./cmd/news-cli'
            }
        }

        stage('Test') {
            steps {
                sh 'go test -count=1 -v ./...'
            }
        }
    }

    post {
        success {
            echo 'Build and tests completed successfully.'
        }

        failure {
            echo 'Build or tests failed.'
        }

        always {
            echo 'Pipeline execution completed.'
        }
    }
}
