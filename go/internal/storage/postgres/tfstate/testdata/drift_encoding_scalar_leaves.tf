resource "aws_instance" "web" {
  instance_type = "t3.micro"
  monitoring    = true
  ami           = "ami-0123456789abcdef0"
  ebs_block_device {
    volume_size = 100
  }
}
