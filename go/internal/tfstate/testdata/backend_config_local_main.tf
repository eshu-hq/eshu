terraform {
  required_version = ">= 1.5.0"
  backend "local" {}
}

resource "aws_instance" "local_backend_demo" {
  ami = "ami-0localbackend000001"
}
