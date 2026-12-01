/** The 64 districts of Bangladesh by division (spellings as the bd-v1 address parser accepts them). */
export const DISTRICTS: { division: string; districts: string[] }[] = [
  {
    division: 'Dhaka',
    districts: [
      'Dhaka',
      'Gazipur',
      'Narayanganj',
      'Narsingdi',
      'Manikganj',
      'Munshiganj',
      'Tangail',
      'Kishoreganj',
      'Faridpur',
      'Gopalganj',
      'Madaripur',
      'Rajbari',
      'Shariatpur',
    ],
  },
  {
    division: 'Chattogram',
    districts: ['Chattogram', "Cox's Bazar", 'Cumilla', 'Feni', 'Noakhali', 'Lakshmipur', 'Chandpur', 'Brahmanbaria', 'Rangamati', 'Khagrachhari', 'Bandarban'],
  },
  { division: 'Rajshahi', districts: ['Rajshahi', 'Bogura', 'Pabna', 'Sirajganj', 'Natore', 'Naogaon', 'Chapainawabganj', 'Joypurhat'] },
  { division: 'Khulna', districts: ['Khulna', 'Jashore', 'Satkhira', 'Bagerhat', 'Kushtia', 'Jhenaidah', 'Magura', 'Narail', 'Chuadanga', 'Meherpur'] },
  { division: 'Barishal', districts: ['Barishal', 'Patuakhali', 'Bhola', 'Pirojpur', 'Barguna', 'Jhalokati'] },
  { division: 'Sylhet', districts: ['Sylhet', 'Moulvibazar', 'Habiganj', 'Sunamganj'] },
  { division: 'Rangpur', districts: ['Rangpur', 'Dinajpur', 'Kurigram', 'Gaibandha', 'Nilphamari', 'Lalmonirhat', 'Thakurgaon', 'Panchagarh'] },
  { division: 'Mymensingh', districts: ['Mymensingh', 'Jamalpur', 'Netrokona', 'Sherpur'] },
]
